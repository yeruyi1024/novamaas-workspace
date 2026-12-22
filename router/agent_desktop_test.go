package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentDesktopRoutes(t *testing.T) {
	fixture := setupDocumentationFixture(t)
	for _, path := range []string{"/api/user/profile", "/api/user/quota", "/api/user/profile-summary", "/api/models/available"} {
		r := fixture.request(path, fixture.tokens[common.RoleAdminUser])
		assert.Equal(t, http.StatusUnauthorized, r.Code, path)
	}
	r := fixture.request("/api/models/search", "")
	assert.NotEqual(t, 200, r.Code)
	common.OptionMapRWMutex.Lock()
	common.OptionMap["HeaderNavModules"] = `{"pricing":{"enabled":true,"requireAuth":true}}`
	common.OptionMapRWMutex.Unlock()
	r = fixture.request("/api/models/pricing-catalog", "")
	require.Equal(t, 200, r.Code)
	assert.JSONEq(t, `{"code":0,"data":{"textModels":[],"imageModels":[],"videoModels":[]}}`, r.Body.String())
}

func TestAgentAccountAndPresets(t *testing.T) {
	fixture := setupDocumentationFixture(t)
	user := fixture.users[common.RoleCommonUser]
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}))
	require.NoError(t, db.Model(&user).Updates(map[string]any{"quota": int(common.QuotaPerUnit * 50), "display_name": "小林", "used_quota": int(common.QuotaPerUnit * 7)}).Error)
	cfg := operation_setting.GetGeneralSetting()
	old := cfg.QuotaDisplayType
	cfg.QuotaDisplayType = "USD"
	t.Cleanup(func() { cfg.QuotaDisplayType = old })
	session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "desktop-test")
	require.NoError(t, err)
	get := func(path string) map[string]any {
		r := fixture.request("/api/user/"+path+"?userId=999", session.AccessToken)
		require.Equal(t, 200, r.Code, r.Body.String())
		var body struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &body))
		require.Zero(t, body.Code)
		return body.Data
	}
	profile := get("profile")
	assert.Equal(t, "小林", profile["nickname"])
	assert.Equal(t, float64(user.Id), profile["id"])
	assert.IsType(t, "", profile["yid"])
	assert.Contains(t, profile, "avatarUrl")
	assert.NotContains(t, profile, "permissions")
	assert.NotContains(t, profile, "email")
	wallet := get("quota")
	assert.Equal(t, "free", wallet["subscriptionStatus"])
	assert.Equal(t, "NovaMaaS", wallet["planName"])
	assert.Equal(t, 0.0, wallet["creditsLimit"])
	assert.Equal(t, 7.0, wallet["creditsUsed"])
	assert.Equal(t, 50.0, wallet["creditsRemaining"])
	assert.Equal(t, []any{}, get("profile-summary")["creditItems"])
	require.NoError(t, db.Create(&model.SubscriptionPlan{Id: 77501, Title: "Pro"}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, PlanId: 77501, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(common.QuotaPerUnit * 3), AmountUsed: int64(common.QuotaPerUnit)}).Error)
	for _, tc := range []struct {
		pref                   string
		remaining, limit, used float64
		items                  int
	}{
		{"subscription_first", 52, 3, 1, 1},
		{"wallet_first", 52, 3, 1, 1},
		{"subscription_only", 2, 3, 1, 1},
		{"wallet_only", 50, 0, 7, 0},
	} {
		user.SetSetting(dto.UserSetting{BillingPreference: tc.pref})
		require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
		quota := get("quota")
		summary := get("profile-summary")
		assert.Equal(t, "active", quota["subscriptionStatus"])
		assert.Equal(t, "Pro", quota["planName"])
		assert.Equal(t, tc.remaining, quota["creditsRemaining"], tc.pref)
		assert.Equal(t, tc.limit, quota["creditsLimit"], tc.pref)
		assert.Equal(t, tc.used, quota["creditsUsed"], tc.pref)
		assert.Equal(t, quota["creditsRemaining"], summary["totalCreditsRemaining"])
		assert.Len(t, summary["creditItems"], tc.items)
	}
	for _, id := range []string{"yd-fast", "yd-ultra"} {
		r := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/models/"+id+"/resolve", strings.NewReader(`{"sessionId":"s1","requiresImage":false}`))
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		fixture.engine.ServeHTTP(r, req)
		require.Equal(t, 200, r.Code)
		assert.Contains(t, r.Body.String(), "当前未启用模型预设")
		assert.NotContains(t, r.Body.String(), `"code":0`)
	}
}
