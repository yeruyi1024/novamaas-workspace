package helper

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHyImageParams(t *testing.T) {
	for _, extra := range []string{`"n":0`, `"n":2`, `"n":-1`, `"n":18446744073709551616`, `"n":null`, `"stream":true`, `"quality":"high"`, `"size":"8192x513"`, `"size":"255x512"`, `"size":"8193x256"`, `"messages":[]`, `"background":"transparent"`, `"allow_auto_multi":true`, `"response_format":"url"`, `"image":"img"`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"hy-image-v3.5","prompt":"apple",`+extra+"}"))
		c.Request.Header.Set("Content-Type", "application/json")
		_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		assert.Error(t, err, extra)
	}
	for _, n := range []string{"0", "1", "2"} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for k, v := range map[string]string{"model": common.HyImageModel, "prompt": "apple", "size": "8192x512", "stream": "false", "n": n} {
			require.NoError(t, writer.WriteField(k, v))
		}
		require.NoError(t, writer.Close())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set("original_model", common.HyImageModel)
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		if n == "1" {
			require.NoError(t, err)
		} else {
			assert.Error(t, err)
		}
	}
}

func TestHyImageQuota(t *testing.T) {
	original := config.GlobalConfig.ExportAllConfigs()
	fx := operation_setting.ModelExchangeRate()
	groups, special := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		operation_setting.SetModelExchangeRate(fx)
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(special))
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
		require.NoError(t, config.GlobalConfig.LoadFromDB(original))
	})
	operation_setting.SetModelExchangeRate(7)
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"hy-image-v3.5":{"input_per_million":10}}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"images":0.8,"full":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"customer":{"images":0.76}}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.TimePricingOptionKey: `{"hy-image-v3.5":{"enabled":true,"timezone":"UTC","rules":[{"weekdays":[1],"start":"00:00","end":"08:00","multiplier":0.5}]}}`}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	for _, tt := range []struct {
		group string
		hour  int
		want  []int
	}{
		{"full", 10, []int{10714, 14286, 16071, 21429}},
		{"images", 10, []int{8143, 10857, 12214, 16286}},
		{"images", 1, []int{4071, 5429, 6107, 8143}},
	} {
		info := &relaycommon.RelayInfo{OriginModelName: common.HyImageModel, UserGroup: "customer", UsingGroup: tt.group, StartTime: time.Date(2026, 12, 21, tt.hour, 0, 0, 0, time.UTC)}
		p, err := ModelPriceHelper(c, info, 21, &types.TokenCountMeta{MaxTokens: 1584, ImagePriceRatio: 2})
		require.NoError(t, err)
		assert.Equal(t, tt.want[3], p.QuotaToPreConsume)
		assert.True(t, info.ForcePreConsume)
		for i, tokens := range []int{15000, 20000, 22500, 30000} {
			actual, err := info.HyImageQuota(tokens)
			require.NoError(t, err)
			assert.Equal(t, tt.want[i], actual)
		}
	}
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"hy-image-v3.5":{"per_request":0.1}}`))
	_, err := ModelPriceHelper(c, &relaycommon.RelayInfo{OriginModelName: common.HyImageModel, UsingGroup: "full"}, 21, &types.TokenCountMeta{})
	assert.Error(t, err)
}
