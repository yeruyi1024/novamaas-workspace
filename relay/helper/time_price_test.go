package helper

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimePriceFrozenAcrossRetries(t *testing.T) {
	saved := config.GlobalConfig.ExportAllConfigs()
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldGroups := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"scheduled":0.8,"backup":0.6}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"scheduled-test":0.02}`))
	const rules = `{"scheduled-test":{"enabled":true,"timezone":"Asia/Shanghai","rules":[{"weekdays":[1],"start":"00:00","end":"08:00","multiplier":0.5}]}}`
	require.NoError(t, billing_setting.ValidateTimePricingJSON(rules))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.TimePricingOptionKey: rules}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	received := time.Date(2026, 12, 20, 23, 59, 0, 0, time.UTC)
	common.SetContextKey(ctx, constant.ContextKeyRequestReceivedTime, received)
	info := &relaycommon.RelayInfo{
		OriginModelName: "scheduled-test", UsingGroup: "scheduled", UserGroup: "scheduled",
		StartTime: received.Add(time.Minute),
	}
	price, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	require.NotNil(t, info.TimePrice)
	assert.Equal(t, common.QuotaFromFloat(0.008*common.QuotaPerUnit), price.Quota)
	assert.Equal(t, 0.8, info.TimePrice.BaseGroupRatio)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.TimePricingOptionKey: "{}"}))
	ctx.Set("auto_group", "backup")
	retry, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	assert.Equal(t, 0.3, retry.GroupRatioInfo.GroupRatio)
	assert.Equal(t, 0.6, info.TimePrice.BaseGroupRatio)
	assert.Equal(t, common.QuotaFromFloat(0.006*common.QuotaPerUnit), retry.Quota)
	next, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{OriginModelName: info.OriginModelName, UserGroup: "scheduled"})
	require.NoError(t, err)
	assert.Equal(t, 0.6, next.GroupRatioInfo.GroupRatio)
}

func TestTimePriceMatchesModelAliasesAndHonorsExplicitOptOut(t *testing.T) {
	saved := config.GlobalConfig.ExportAllConfigs()
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	const rules = `{"gemini-2.5-flash-thinking-*":{"enabled":true,"timezone":"UTC","rules":[{"weekdays":[1],"start":"00:00","end":"24:00","multiplier":0.5}]},"gemini-2.5-flash-thinking-512":{"enabled":false}}`
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.TimePricingOptionKey: rules}))
	at := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	window := billing_setting.MatchTimePrice("gemini-2.5-flash-thinking-1024", at)
	require.NotNil(t, window)
	assert.Equal(t, 0.5, window.Multiplier)
	assert.Nil(t, billing_setting.TimePricingFor("gemini-2.5-flash-thinking-512"))
}
