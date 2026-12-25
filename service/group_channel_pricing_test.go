package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSaleSnapshotTokenSettlement(t *testing.T) {
	truncate(t)
	const id = 81
	seedUser(t, id, 10000)
	seedToken(t, id, id, "isolated", 10000)
	seedChannel(t, id)
	seedChargedAccounting(t, id, id, id, 1000, 1)
	task := makeTask(id, id, 1000, id, BillingSourceWallet, 0)
	bc := task.PrivateData.BillingContext
	bc.SaleSnapshot = types.SaleSnapshot{SaleSnapshotVersion: 1, SaleBaseRatio: common.GetPointer(.8), SaleRatioSource: "channel", SaleRuleVersion: 1}
	bc.ModelPrice, bc.ModelRatio, bc.GroupRatio = -1, 1, .8
	require.NoError(t, model.DB.Create(task).Error)
	var stale model.Task
	require.NoError(t, model.DB.First(&stale, task.ID).Error)
	groups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":0.6}`))
	RecalculateTaskQuotaByTokens(t.Context(), task, 1000)
	RecalculateTaskQuotaByTokens(t.Context(), &stale, 1000)
	assert.Equal(t, 800, getTaskQuota(t, task.ID))
	assert.Equal(t, 10200, getUserQuota(t, id))
	assert.Equal(t, 10200, getTokenRemainQuota(t, id))
	var logs []model.Log
	require.NoError(t, model.DB.Where("user_id = ? AND type = ?", id, model.LogTypeRefund).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Contains(t, logs[0].Other, `"sale_rule_version":1`)
	bc.SaleBaseRatio = nil
	RecalculateTaskQuotaByTokens(t.Context(), task, 3000)
	assert.True(t, bc.SaleReconciliationRequired)
	assert.Equal(t, 800, getTaskQuota(t, task.ID))
}

func TestSaleSnapshotLegacyTaskUsesHistoricalRules(t *testing.T) {
	truncate(t)
	const id = 82
	seedUser(t, id, 10000)
	seedToken(t, id, id, "legacy", 10000)
	seedChannel(t, id)
	seedChargedAccounting(t, id, id, id, 1000, 1)
	task := makeTask(id, id, 1000, id, BillingSourceWallet, 0)
	bc := task.PrivateData.BillingContext
	bc.OriginModelName = "legacy-task"
	bc.ModelRatio, bc.GroupRatio = 1, .8
	require.NoError(t, model.DB.Create(task).Error)
	prices, groups := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"legacy-task":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":0.6}`))
	RecalculateTaskQuotaByTokens(t.Context(), task, 1000)
	assert.Equal(t, 600, getTaskQuota(t, task.ID))
}

func TestSaleSnapshotPerSecondVideo(t *testing.T) {
	db := setupVideoBillingSettlementDB(t)
	task := newVideoSettlementTask(t, db, 80000, model.VideoPerSecondBillingContext{})
	bc := task.PrivateData.BillingContext
	bc.SaleSnapshot = types.SaleSnapshot{SaleSnapshotVersion: 1, SaleRatioSource: "channel", SaleRuleVersion: 2, SaleBaseRatio: common.GetPointer(.8)}
	bc.GroupRatio = .4
	bc.TimeMultiplier = .5
	require.NoError(t, db.Create(task).Error)
	result := &relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{Resolution: "720P", OutputVideoSeconds: 3, HasOutputDuration: true}}
	settleTaskBillingOnCompleteWithChannel(t.Context(), &model.Channel{Id: task.ChannelId, Type: constant.ChannelTypeAli}, nil, task, result)
	assert.Equal(t, 60000, getTaskQuota(t, task.ID))
	assertVideoSettlementBalance(t, db, task, 1020000, 1)
}

func TestChannelPricingRealtimeAudio(t *testing.T) {
	truncate(t)
	const id = 83
	seedUser(t, id, 10000)
	seedToken(t, id, id, "realtime", 10000)
	seedChannel(t, id)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id}, UserId: id, TokenId: id, TokenKey: "realtime", OriginModelName: "audio-test", UsingGroup: "default", StartTime: time.Now(), ForcePreConsume: true, ChannelPricing: true}
	info.UserSetting.BillingPreference = "wallet_only"
	info.PriceData = types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: .8, SaleSnapshot: types.SaleSnapshot{SaleBaseRatio: common.GetPointer(.8), SaleSnapshotVersion: 1, SaleRatioSource: "channel", SaleRuleVersion: 1}}}
	require.Nil(t, ReserveAttempt(ctx, info, 100))
	usage := &dto.RealtimeUsage{InputTokens: 1000, TotalTokens: 1000}
	usage.InputTokenDetails.AudioTokens = 1000
	require.NoError(t, PreWssConsumeQuota(ctx, info, usage))
	assert.Equal(t, 900, info.Billing.GetPreConsumedQuota())
	PostWssConsumeQuota(ctx, info, info.OriginModelName, usage, "")
	assert.Equal(t, 9200, getUserQuota(t, id))
	assert.Equal(t, 9200, getTokenRemainQuota(t, id))
}

func TestChannelPricingSubscriptionReserve(t *testing.T) {
	truncate(t)
	const id = 84
	seedSubscription(t, id, id, 900, 600)
	seedToken(t, id, id, "sub", 1000)
	info := &relaycommon.RelayInfo{UserId: id, TokenId: id, TokenKey: "sub", ChannelPricing: true, ForcePreConsume: true}
	session := &BillingSession{relayInfo: info, preConsumedQuota: 600, tokenConsumed: 600, funding: &SubscriptionFunding{subscriptionId: id, preConsumed: 600}}
	require.NoError(t, session.Reserve(800))
	assert.Equal(t, int64(800), getSubscriptionUsed(t, id))
	require.Error(t, session.Reserve(1000))
	assert.Equal(t, 800, getTokenRemainQuota(t, id))
	require.NoError(t, session.Settle(700))
	require.NoError(t, session.Settle(700))
	assert.Equal(t, int64(700), getSubscriptionUsed(t, id))
	assert.Equal(t, 900, getTokenRemainQuota(t, id))
}
