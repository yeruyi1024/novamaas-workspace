package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func agentTestRequest(t *testing.T, r http.Handler, path, access string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestAgentDesktopLogin(t *testing.T) {
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() { model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis })
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.AuthFlow{}, &model.UserSubscription{}))
	user := model.User{Username: "desktop", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AuthVersion: 1, Group: "default", Quota: 500000}
	require.NoError(t, db.Create(&user).Error)
	dashboard, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "web")
	require.NoError(t, err)
	r := gin.New()
	r.POST("/authorize", middleware.UserAuth(), AgentAuthorize)
	r.POST("/exchange", AgentExchange)
	r.POST("/refresh", AgentRefresh)
	r.POST("/logout", middleware.AgentAuth(), AgentLogout)
	state := "123+abc"
	request := gin.H{"source": "electron", "state": state, "redirect_uri": "http://127.0.0.1:41234/auth/callback?return_to=home%3Fa%3D1"}
	resp := agentTestRequest(t, r, "/authorize", dashboard.AccessToken, request)
	require.Equal(t, 200, resp.Code, resp.Body.String())
	var result struct{ Data struct{ Callback string } }
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &result))
	u, err := url.Parse(result.Data.Callback)
	require.NoError(t, err)
	assert.Equal(t, "home?a=1", u.Query().Get("return_to"))
	assert.Equal(t, state, u.Query().Get("state"))
	require.NotEmpty(t, u.Query().Get("code"))
	exchange := gin.H{"authCode": u.Query().Get("code"), "userId": "999"}
	resp = agentTestRequest(t, r, "/exchange", "", exchange)
	require.Equal(t, 200, resp.Code, resp.Body.String())
	var session struct {
		Code int
		Data struct {
			AccessToken, RefreshToken string
			User                      struct{ Yid, Nickname string }
			Quota                     service.AgentQuotaView
		}
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &session))
	assert.Zero(t, session.Code)
	assert.Equal(t, fmt.Sprint(user.Id), session.Data.User.Yid)
	assert.Equal(t, "desktop", session.Data.User.Nickname)
	assert.Equal(t, "free", session.Data.Quota.SubscriptionStatus)
	assert.Positive(t, session.Data.Quota.CreditsRemaining)
	token, err := model.GetAgentToken(user.Id)
	require.NoError(t, err)
	assert.NotContains(t, resp.Body.String(), token.Key)
	assert.Empty(t, resp.Result().Cookies())
	assert.Equal(t, 401, agentTestRequest(t, r, "/exchange", "", exchange).Code)
	assert.Equal(t, 401, agentTestRequest(t, r, "/authorize", session.Data.AccessToken, request).Code)
	assert.Equal(t, 401, agentTestRequest(t, r, "/logout", dashboard.AccessToken, nil).Code)
	assert.Equal(t, 401, agentTestRequest(t, r, "/refresh", "", gin.H{"refreshToken": dashboard.RefreshToken}).Code)
	_, _, err = service.RefreshLoginSession(session.Data.RefreshToken, "", "", "")
	require.ErrorIs(t, err, service.ErrRefreshTokenInvalid)
	resp = agentTestRequest(t, r, "/refresh", "", gin.H{"refreshToken": session.Data.RefreshToken})
	require.Equal(t, 200, resp.Code)
	var rotated struct {
		Data struct{ AccessToken, RefreshToken string }
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &rotated))
	require.NotEmpty(t, rotated.Data.RefreshToken)
	assert.NotEqual(t, session.Data.RefreshToken, rotated.Data.RefreshToken)
	assert.Equal(t, 200, agentTestRequest(t, r, "/logout", rotated.Data.AccessToken, nil).Code)
	assert.Equal(t, 401, agentTestRequest(t, r, "/refresh", "", gin.H{"refreshToken": rotated.Data.RefreshToken}).Code)
	assert.Equal(t, 401, agentTestRequest(t, r, "/logout", rotated.Data.AccessToken, nil).Code)
	_, _, err = service.RefreshLoginSession(dashboard.RefreshToken, "", "", "")
	require.NoError(t, err)
	still, err := model.GetAgentToken(user.Id)
	require.NoError(t, err)
	assert.Equal(t, token.Id, still.Id)
}

func TestAgentCallbackDestinations(t *testing.T) {
	u, err := agentCallbackURL("", "")
	require.NoError(t, err)
	assert.Equal(t, "novapath://auth/callback", u.String())
	for _, uri := range []string{"", "https://example.org/auth/callback", "http://127.0.0.1:99999/auth/callback", "http://127.0.0.1:42/other", "http://127.0.0.1:42/auth/callback?code=duplicate", "http://user@127.0.0.1:42/auth/callback"} {
		_, err := agentCallbackURL(uri, "state")
		assert.Error(t, err, uri)
	}
	_, err = agentCallbackURL("http://127.0.0.1:42/auth/callback", "")
	assert.Error(t, err)
}

func TestAgentSystemTokenRestrictions(t *testing.T) {
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() { model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis })
	db := setupTokenControllerTestDB(t)
	ordinary := seedToken(t, db, 7, "novapath", "ordinary-key")
	token, err := model.GetOrCreateAgentToken(7)
	require.NoError(t, err)
	require.NotEqual(t, ordinary.Id, token.Id)
	require.NotNil(t, token.SystemType)
	assert.Equal(t, "agnet", *token.SystemType)
	_, err = model.ValidateUserToken(token.Key)
	require.ErrorIs(t, err, model.ErrTokenInvalid)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", 7) })
	r.POST("/create", AddToken)
	r.POST("/update", UpdateToken)
	r.POST("/settings", UpdateAgentSettings)
	r.POST("/key/:id", GetTokenKey)
	r.POST("/keys", GetTokenKeysBatch)
	r.POST("/delete/:id", DeleteToken)
	r.POST("/batch", DeleteTokenBatch)
	ids := gin.H{"ids": []int{ordinary.Id, token.Id}}
	for _, tc := range []struct {
		path string
		body any
	}{
		{"/create", gin.H{"name": " NovaPath "}},
		{"/create", gin.H{"name": "other", "system_type": "agnet"}},
		{"/update", gin.H{"id": token.Id, "name": "other"}},
		{"/update", gin.H{"id": ordinary.Id, "name": "other", "system_type": "agnet"}},
		{fmt.Sprintf("/key/%d", token.Id), nil}, {"/keys", ids}, {fmt.Sprintf("/delete/%d", token.Id), nil}, {"/batch", ids},
	} {
		w := agentTestRequest(t, r, tc.path, "", tc.body)
		assert.Contains(t, w.Body.String(), `"success":false`, tc.path)
		assert.NotContains(t, w.Body.String(), token.Key)
		assert.NotContains(t, w.Body.String(), ordinary.Key)
	}
	_, err = model.GetTokenByIds(ordinary.Id, 7)
	require.NoError(t, err)
	w := agentTestRequest(t, r, "/update?status_only=true", "", gin.H{"id": token.Id, "status": common.TokenStatusDisabled})
	require.Contains(t, w.Body.String(), `"success":false`)
	w = agentTestRequest(t, r, "/settings", "", gin.H{
		"status": common.TokenStatusDisabled, "expired_time": -1, "unlimited_quota": true,
		"group": "", "auto_groups": []string{}, "cross_group_retry": false, "model_limits": "", "allow_ips": "",
	})
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 3, "used_quota": 17}).Error)
	require.NoError(t, db.Delete(token).Error)
	restored, err := model.GetOrCreateAgentToken(7)
	require.NoError(t, err)
	assert.Equal(t, token.Id, restored.Id)
	assert.Equal(t, common.TokenStatusDisabled, restored.Status)
	assert.False(t, restored.UnlimitedQuota)
	assert.Equal(t, 3, restored.RemainQuota)
	assert.Equal(t, 17, restored.UsedQuota)
}
