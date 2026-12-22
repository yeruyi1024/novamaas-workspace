package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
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
	require.NoError(t, db.Model(&user).Updates(map[string]any{"quota": int(common.QuotaPerUnit * 50), "display_name": "小林"}).Error)
	cfg := operation_setting.GetGeneralSetting()
	old := cfg.QuotaDisplayType
	cfg.QuotaDisplayType = "USD"
	t.Cleanup(func() { cfg.QuotaDisplayType = old })
	engine := gin.New()
	setAgentDesktopRoutes(engine.Group("/api"), func(c *gin.Context) { c.Set("id", user.Id) })
	get := func(path string) map[string]any {
		r := httptest.NewRecorder()
		engine.ServeHTTP(r, httptest.NewRequest("GET", "/api/user/"+path+"?userId=999", nil))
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
	assert.Equal(t, 50.0, get("quota")["creditsRemaining"])
	require.NoError(t, db.Create(&model.SubscriptionPlan{Id: 77501, Title: "Pro"}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: user.Id, PlanId: 77501, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(common.QuotaPerUnit * 3), AmountUsed: int64(common.QuotaPerUnit)}).Error)
	snapshot, err := service.GetAgentAccountSnapshot(user.Id)
	require.NoError(t, err)
	quota := get("quota")
	summary := get("profile-summary")
	assert.Equal(t, "active", quota["subscriptionStatus"])
	assert.Equal(t, "Pro", quota["planName"])
	assert.Equal(t, 2.0, quota["creditsRemaining"])
	assert.Equal(t, snapshot.Quota.CreditsRemaining, quota["creditsRemaining"])
	assert.Equal(t, quota["creditsRemaining"], summary["totalCreditsRemaining"])
	assert.Len(t, summary["creditItems"], 1)
	for _, id := range []string{"yd-fast", "yd-ultra"} {
		r := httptest.NewRecorder()
		engine.ServeHTTP(r, httptest.NewRequest("POST", "/api/models/"+id+"/resolve", strings.NewReader(`{"sessionId":"s1","requiresImage":false}`)))
		require.Equal(t, 200, r.Code)
		assert.Contains(t, r.Body.String(), "当前未启用模型预设")
		assert.NotContains(t, r.Body.String(), `"code":0`)
	}
}
