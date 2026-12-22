package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentRefreshLimitAllowsLogoutAndReauthorization(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.Token{}, &model.AuthFlow{}, &model.UserSubscription{}))
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	oldDB, oldRedis, oldClient := model.DB, common.RedisEnabled, common.RDB
	oldLimit, oldEnabled, oldWindow := common.CriticalRateLimitNum, common.CriticalRateLimitEnable, common.CriticalRateLimitDuration
	oldSecret, oldSecure := common.SessionSecret, common.SessionCookieSecure
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, common.RDB = oldDB, oldRedis, oldClient
		common.CriticalRateLimitNum, common.CriticalRateLimitEnable, common.CriticalRateLimitDuration = oldLimit, oldEnabled, oldWindow
		common.SessionSecret, common.SessionCookieSecure = oldSecret, oldSecure
		require.NoError(t, client.Close())
		require.NoError(t, sqlDB.Close())
	})
	model.DB, common.RedisEnabled, common.RDB = db, true, client
	common.CriticalRateLimitNum, common.CriticalRateLimitEnable, common.CriticalRateLimitDuration = 2, true, 60
	common.SessionSecret, common.SessionCookieSecure = "agent-router-test", false
	user := model.User{Username: "desktop", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AuthVersion: 1, Group: "default", Quota: 500000}
	require.NoError(t, db.Create(&user).Error)
	web, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "web")
	require.NoError(t, err)
	engine := gin.New()
	SetApiRouter(engine)
	request := func(path, token string, body gin.H, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		data, err := common.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if path == "/api/user/auth/refresh" {
			req.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: web.RefreshToken})
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, "%s: %s", path, w.Body.String())
		return w
	}
	type grant struct {
		Data struct{ AccessToken, RefreshToken string }
	}
	login := func() grant {
		t.Helper()
		res := request("/api/agent/authorize", web.AccessToken, gin.H{"source": "electron"}, 200)
		var authorization struct{ Data struct{ Callback string } }
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &authorization))
		callback, err := url.Parse(authorization.Data.Callback)
		require.NoError(t, err)
		res = request("/api/auth/exchange", "", gin.H{"authCode": callback.Query().Get("code")}, 200)
		var session grant
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &session))
		require.NotEmpty(t, session.Data.AccessToken)
		return session
	}
	session := login()
	for _, path := range []string{"/api/user/profile", "/api/user/profile-summary", "/api/user/quota"} {
		res := request(path, session.Data.AccessToken, nil, 200)
		assert.Contains(t, res.Body.String(), `"code":0`)
		request(path, "", nil, 401)
	}
	request("/api/models/available", session.Data.AccessToken, nil, 404)
	request("/api/models/pricing-catalog", "", nil, 404)
	request("/api/models/1", session.Data.AccessToken, nil, 401)
	for range 2 {
		res := request("/api/auth/refresh", "", gin.H{"refreshToken": session.Data.RefreshToken}, 200)
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &session))
	}
	limited := request("/api/auth/refresh", "", gin.H{"refreshToken": session.Data.RefreshToken}, 429)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	request("/api/auth/logout", session.Data.AccessToken, gin.H{}, 200)
	request("/api/user/profile", session.Data.AccessToken, nil, 401)
	request("/api/user/auth/refresh", "", gin.H{}, 200)
	next := login()
	request("/api/user/profile", next.Data.AccessToken, nil, 200)
	request("/api/auth/logout", next.Data.AccessToken, gin.H{}, 200)
}
