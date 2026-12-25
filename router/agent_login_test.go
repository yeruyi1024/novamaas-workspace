package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentRefreshLimitAllowsLogoutAndReauthorization(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSession{}, &model.AuthFlow{}, &model.UserSubscription{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	previousMode := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	model.InvalidatePricingCache()
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = previousMode
		model.InvalidatePricingCache()
	})
	require.NoError(t, db.Create(&model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "desktop"}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", ChannelId: 1, Enabled: true, Model: "desktop-chat"}).Error)
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	oldLimit, oldEnabled, oldWindow := common.CriticalRateLimitNum, common.CriticalRateLimitEnable, common.CriticalRateLimitDuration
	oldSecret, oldSecure := common.SessionSecret, common.SessionCookieSecure
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		common.CriticalRateLimitNum, common.CriticalRateLimitEnable, common.CriticalRateLimitDuration = oldLimit, oldEnabled, oldWindow
		common.SessionSecret, common.SessionCookieSecure = oldSecret, oldSecure
		require.NoError(t, client.Close())
	})
	common.RedisEnabled, common.RDB = true, client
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
		Data struct {
			AccessToken, RefreshToken string
			User                      service.AgentUser
			Quota                     service.AgentQuotaView
		}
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
	assert.Equal(t, strconv.Itoa(user.Id), session.Data.User.YID)
	assert.Equal(t, session.Data.User.YID, session.Data.User.UserID)
	assert.Equal(t, user.Username, session.Data.User.Nickname)
	assert.Equal(t, "personal", session.Data.User.AccountMode)
	assert.Equal(t, "free", session.Data.Quota.SubscriptionStatus)
	for _, path := range []string{"/api/user/profile", "/api/user/profile-summary", "/api/user/quota"} {
		request(path, "", nil, 401)
	}
	var profile struct{ Data service.AgentProfile }
	require.NoError(t, common.Unmarshal(request("/api/user/profile", session.Data.AccessToken, nil, 200).Body.Bytes(), &profile))
	assert.Equal(t, session.Data.User.YID, profile.Data.YID)
	assert.Equal(t, session.Data.User.Nickname, profile.Data.Nickname)
	var summary struct{ Data service.AgentSummary }
	require.NoError(t, common.Unmarshal(request("/api/user/profile-summary", session.Data.AccessToken, nil, 200).Body.Bytes(), &summary))
	assert.Equal(t, session.Data.Quota.CreditsRemaining, summary.Data.TotalCreditsRemaining)
	var refreshed struct{ Data service.AgentQuotaView }
	require.NoError(t, common.Unmarshal(request("/api/user/quota", session.Data.AccessToken, nil, 200).Body.Bytes(), &refreshed))
	assert.Equal(t, session.Data.Quota, refreshed.Data)
	key, err := model.GetAgentToken(user.Id)
	require.NoError(t, err)
	available := request("/api/models/available?userId=999", session.Data.AccessToken, nil, 200)
	assert.NotContains(t, available.Body.String(), key.Key)
	var catalog struct {
		Data []struct{ ModelID, APIFormat string }
	}
	require.NoError(t, common.Unmarshal(available.Body.Bytes(), &catalog))
	require.Len(t, catalog.Data, 1)
	assert.Equal(t, "desktop-chat", catalog.Data[0].ModelID)
	assert.Equal(t, "openai", catalog.Data[0].APIFormat)
	public := request("/api/models/pricing-catalog", "", nil, 200)
	assert.Contains(t, public.Body.String(), `"modelId":"desktop-chat"`)
	request("/api/models/available", "", nil, 401)
	request("/api/models/available", key.Key, nil, 401)
	request("/api/models/yd-fast/resolve", "", gin.H{"sessionId": "s1", "requiresImage": false}, 401)
	request("/api/models/1", session.Data.AccessToken, nil, 401)
	for range 2 {
		res := request("/api/auth/refresh", "", gin.H{"refreshToken": session.Data.RefreshToken}, 200)
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &session))
	}
	limited := request("/api/auth/refresh", "", gin.H{"refreshToken": session.Data.RefreshToken}, 429)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
	request("/api/auth/logout", session.Data.AccessToken, gin.H{}, 200)
	request("/api/user/profile", session.Data.AccessToken, nil, 401)
	request("/api/models/available", session.Data.AccessToken, nil, 401)
	request("/api/user/auth/refresh", "", gin.H{}, 200)
	require.NoError(t, db.Model(key).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 5000}).Error)
	next := login()
	assert.Equal(t, service.AgentQuotaAmount(5000), next.Data.Quota.CreditsRemaining)
	request("/api/user/profile", next.Data.AccessToken, nil, 200)
	request("/api/auth/logout", next.Data.AccessToken, gin.H{}, 200)
}
