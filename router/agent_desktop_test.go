package router

import (
	"net/http"
	"net/http/httptest"
	"strconv"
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
	assert.Equal(t, strconv.Itoa(user.Id), profile["yid"])
	assert.Equal(t, "personal", profile["accountMode"])
	assert.Equal(t, float64(user.Status), profile["status"])
	assert.NotContains(t, profile, "userId")
	assert.Nil(t, profile["avatarUrl"])
	assert.Contains(t, profile, "avatarUrl")
	assert.NotContains(t, profile, "permissions")
	assert.NotContains(t, profile, "email")
	key, err := model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	require.NoError(t, db.Model(key).Updates(map[string]any{"unlimited_quota": false, "remain_quota": int(common.QuotaPerUnit * 10)}).Error)
	wallet := get("quota")
	assert.Equal(t, "free", wallet["subscriptionStatus"])
	assert.Empty(t, wallet["planName"])
	assert.Equal(t, 0.0, wallet["creditsLimit"])
	assert.Equal(t, 0.0, wallet["creditsUsed"])
	assert.Equal(t, 50.0, wallet["creditsRemaining"])
	assert.Equal(t, []any{}, get("profile-summary")["creditItems"])
	// Read the ledger states in the design example: two charges, then a refund.
	// Agent account queries themselves must never debit the wallet or token.
	first, second := int64(common.QuotaPerUnit*0.02), int64(common.QuotaPerUnit*0.03)
	assert.Equal(t, 0.05, service.AgentQuotaAmount(first+second))
	for _, tc := range []struct {
		spent int64
		want  float64
	}{{first, 49.98}, {first + second, 49.95}, {first, 49.98}, {0, 50}} {
		require.NoError(t, db.Model(&user).Update("quota", int64(common.QuotaPerUnit*50)-tc.spent).Error)
		require.NoError(t, db.Model(key).Update("remain_quota", int64(common.QuotaPerUnit*10)-tc.spent).Error)
		assert.Equal(t, tc.want, get("quota")["creditsRemaining"])
		summary := get("profile-summary")
		assert.Equal(t, tc.want, summary["totalCreditsRemaining"])
		assert.Equal(t, float64(user.Id), summary["id"])
	}
	require.NoError(t, db.Create(&model.SubscriptionPlan{Id: 77501, Title: "Pro"}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, PlanId: 77501, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(common.QuotaPerUnit * 3), AmountUsed: int64(common.QuotaPerUnit)}).Error)
	for _, tc := range []struct {
		pref                   string
		overflow               bool
		remaining, limit, used float64
		items                  int
	}{
		{"subscription_first", false, 2, 3, 1, 1},
		{"subscription_first", true, 52, 3, 1, 1},
		{"wallet_first", false, 52, 3, 1, 1},
		{"subscription_only", true, 2, 3, 1, 1},
		{"wallet_only", false, 50, 0, 0, 0},
	} {
		require.NoError(t, db.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Update("allow_wallet_overflow", tc.overflow).Error)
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
		require.Len(t, summary["creditItems"], tc.items)
		if tc.items > 0 {
			item := summary["creditItems"].([]any)[0].(map[string]any)
			assert.Equal(t, "subscription", item["type"])
			assert.Equal(t, "Pro", item["label"])
			assert.Equal(t, 2.0, item["creditsRemaining"])
			assert.NotEmpty(t, item["expiresAt"])
		}
	}
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("user_id = ?", user.Id).Update("end_time", time.Now().Add(-time.Hour).Unix()).Error)
	assert.Equal(t, "free", get("quota")["subscriptionStatus"])
	assert.Empty(t, get("profile-summary")["creditItems"])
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
