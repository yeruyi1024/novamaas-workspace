package helper

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCNYPricesPreserveGroupTimeAndTaskExchangeRate(t *testing.T) {
	saved := config.GlobalConfig.ExportAllConfigs()
	oldRate := operation_setting.ModelExchangeRate()
	oldGroups := ratio_setting.GroupRatio2JSONString()
	oldQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.QuotaPerUnit = oldQuota
		operation_setting.SetModelExchangeRate(oldRate)
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
	operation_setting.SetModelExchangeRate(7)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"cny":0.8}`))
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"token-test":{"input_per_million":14},"request-test":{"per_request":0.14},"free-test":{"per_request":0}}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.TimePricingOptionKey: `{"token-test":{"enabled":true,"timezone":"UTC","rules":[{"weekdays":[1],"start":"00:00","end":"08:00","multiplier":0.5}]}}`,
	}))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "token-test", UsingGroup: "cny", UserGroup: "cny", StartTime: time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)}
	tokens, err := ModelPriceHelper(ctx, info, 1000000, &types.TokenCountMeta{})
	require.NoError(t, err)
	assert.Equal(t, 400000, tokens.QuotaToPreConsume)
	assert.Equal(t, 1.0, ratio_setting.GetModelRatioCopy()["token-test"])
	assert.Equal(t, 0.02, ratio_setting.GetModelPriceCopy()["request-test"])
	fixed := &relaycommon.RelayInfo{OriginModelName: "request-test", UsingGroup: "cny"}
	price, err := ModelPriceHelperPerCall(ctx, fixed)
	require.NoError(t, err)
	assert.Equal(t, 8000, price.Quota)
	operation_setting.SetModelExchangeRate(8)
	retry, err := ModelPriceHelperPerCall(ctx, fixed)
	require.NoError(t, err)
	assert.Equal(t, 8000, retry.Quota)
	next, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{OriginModelName: "request-test", UsingGroup: "cny"})
	require.NoError(t, err)
	assert.Equal(t, 7000, next.Quota)
	free, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{OriginModelName: "free-test", UsingGroup: "cny"})
	require.NoError(t, err)
	assert.True(t, free.UsePrice)
	assert.Zero(t, free.Quota)
	operation_setting.SetModelExchangeRate(7.3)
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"exact":{"per_request":8.03}}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"cny":1}`))
	exact, err := ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{OriginModelName: "exact", UsingGroup: "cny"})
	require.NoError(t, err)
	assert.Equal(t, 550000, exact.Quota, "¥8.03 / 7.3 is exactly $1.10")
	operation_setting.SetModelExchangeRate(0)
	_, err = ModelPriceHelperPerCall(ctx, &relaycommon.RelayInfo{OriginModelName: "exact", UsingGroup: "cny"})
	require.Error(t, err)
}
