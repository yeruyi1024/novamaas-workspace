package controller

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentConsoleScopeAndSettlement(t *testing.T) {
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	t.Cleanup(func() { model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis })
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.UserSubscription{}, &model.BillingEntry{}, &model.Task{}))
	user := model.User{Username: "console", Status: common.UserStatusEnabled, Group: "default", Quota: 730000}
	require.NoError(t, db.Create(&user).Error)
	getOverview := func() string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/api/agent/overview", nil)
		c.Set("id", user.Id)
		AgentOverview(c)
		return w.Body.String()
	}
	require.Contains(t, getOverview(), `"initialized":false`)
	_, err := model.GetAgentToken(user.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	token, err := model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	require.NoError(t, db.Model(token).Update("status", common.TokenStatusDisabled).Error)
	now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*3600))
	require.NoError(t, db.Create(&model.Task{TaskID: "in-flight", UserId: user.Id, Status: model.TaskStatusQueued}).Error)
	for i, row := range []model.Log{
		{RequestId: "a", Quota: 800, PromptTokens: 6, CompletionTokens: 2},
		{RequestId: "free", Quota: 0},
		{RequestId: "other", TokenId: token.Id + 1, Quota: 90000},
		{RequestId: "pending", Quota: 10000, Other: `{"task_id":"in-flight"}`},
		{RequestId: "settle", Quota: 30, Other: `{"task_id":"old","pre_consumed_quota":20,"actual_quota":50}`},
		{RequestId: "refund", Type: model.LogTypeRefund, Quota: 1000},
		{RequestId: "last", Quota: 55, CreatedAt: now.Add(-2 * time.Hour).Unix()},
		{RequestId: "foreign", UserId: user.Id + 1, Quota: 4000},
	} {
		row.Id = i + 1
		if row.UserId == 0 {
			row.UserId = user.Id
		}
		if row.Type == 0 {
			row.Type = model.LogTypeConsume
		}
		if row.TokenId == 0 {
			row.TokenId = token.Id
		}
		if row.CreatedAt == 0 {
			row.CreatedAt = now.Unix()
		}
		row.TokenName = token.Name
		row.ModelName = "demo"
		require.NoError(t, db.Create(&row).Error)
	}
	overview := getOverview()
	require.Contains(t, overview, `"has_usage":true`)
	require.NotContains(t, overview, token.Key)
	period, err := service.BuildAgentPeriod(t.Context(), user.Id, "month", now)
	require.NoError(t, err)
	require.Len(t, period.Days, 1)
	require.Equal(t, service.AgentUsageTotals{Quota: -170, Calls: 2, Tokens: 8}, period.Total)
	require.Equal(t, period.Total, period.Days[0].AgentUsageTotals)
	require.Equal(t, period.Total, *period.Models["demo"])
	logs, stats, err := model.AgentChargePage(t.Context(), model.CostAccountingFilter{UserID: user.Id, StartTimestamp: period.Start, EndTimestamp: period.End}, 0, 10)
	require.NoError(t, err)
	require.Len(t, logs, 4)
	require.Equal(t, period.Total.Quota, stats.Quota)
	require.Equal(t, period.Total.Calls, stats.Requests)
	week, err := service.BuildAgentPeriod(t.Context(), user.Id, "7d", now)
	require.NoError(t, err)
	require.Len(t, week.Days, 7)
	require.Equal(t, int64(-115), week.Total.Quota)
	_, err = service.BuildAgentPeriod(t.Context(), user.Id, "all", now)
	require.Error(t, err)
}
