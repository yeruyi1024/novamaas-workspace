package tencent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHyImageResponseValidation(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	info := &relaycommon.RelayInfo{OriginModelName: common.HyImageModel, RelayMode: relayconstant.RelayModeImagesGenerations, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, ApiKey: "provider", UpstreamModelName: common.HyImageModel}}
	adaptor := &DispatchAdaptor{}
	adaptor.Init(info)
	req, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "apple", Size: "auto"})
	require.NoError(t, err)
	b, err := common.Marshal(req)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"hy-image-v3.5","messages":[{"role":"user","content":"apple"}],"task_type":"text2image","allow_auto_multi":false}`, string(b))
	info.ParamOverride = map[string]any{"allow_auto_multi": true}
	assert.Error(t, ValidateImageChannel(info))
	info.ParamOverride = nil
	info.ApiKey = "id|key|secret"
	assert.Error(t, ValidateImageChannel(info))
	for _, v := range []string{"null", "0", "-1", "1.25", "30001", "18446744073709551616", `"20000"`} {
		body := `{"status":"succeeded","request_id":"tx","usage":{"total_tokens":21},"tokenhub_usage":{"total_tokens":` + v + `}}`
		result, apiErr := adaptor.DoResponse(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, info)
		require.NotNil(t, apiErr)
		assert.Equal(t, "invalid_usage", result.(*ImageResult).Failure)
		assert.Zero(t, info.HyImageTokens)
	}
	for _, raw := range []string{"https://127.0.0.1/test", "https://aigc-output-image-file-123.cos.ap-guangzhou.myqcloud.com.example.org", "https://hunyuan-image-result-tob-123.cos.ap-guangzhou.myqcloud.com/a.png", "https://user@aigc-output-image-file-123.cos.ap-guangzhou.myqcloud.com/", "https://aigc-output-image-file-123.cos.ap-guangzhou.myqcloud.com:9000/"} {
		_, err := downloadImage(t.Context(), raw)
		assert.Error(t, err)
	}
}
