package helper

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimePriceFrozenAcrossRetriesAndSettlement(t *testing.T) {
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
		StartTime: received.Add(time.Minute), BillingRequestInput: &billingexpr.RequestInput{},
	}
	price, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	require.NotNil(t, info.TimePrice)
	assert.Equal(t, common.QuotaFromFloat(0.008*common.QuotaPerUnit), price.Quota)
	assert.Equal(t, 0.8, info.TimePrice.BaseGroupRatio)
	info.ChannelMeta = &relaycommon.ChannelMeta{CostDiscount: "0.3"}
	info.PriceData = price
	cost := service.BuildCostAccountingInputForSaleQuota(info, price.Quota)
	require.NotNil(t, cost)
	assert.Equal(t, "10000.000000", cost.CostBasisQuota)
	assert.Equal(t, int64(3000), cost.CostQuota)

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.TimePricingOptionKey: "{}",
		billing_setting.BillingModeOptionKey: `{"scheduled-test":"tiered_expr"}`,
		billing_setting.BillingExprOptionKey: `{"scheduled-test":"hour(\"Asia/Shanghai\") == 7 ? tier(\"early\",p*2) : tier(\"late\",p*10)"}`,
	}))
	ctx.Set("auto_group", "backup")
	price, err = ModelPriceHelper(ctx, info, 1000, &types.TokenCountMeta{})
	require.NoError(t, err)
	assert.Equal(t, 0.3, price.GroupRatioInfo.GroupRatio)
	assert.Equal(t, 300, price.QuotaToPreConsume)
	ok, quota, _ := service.TryTieredSettle(info, billingexpr.TokenParams{P: 2000})
	require.True(t, ok)
	assert.Equal(t, 600, quota)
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
