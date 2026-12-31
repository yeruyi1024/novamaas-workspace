package ali

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestQwenActualImageTiers(t *testing.T) {
	assert.Equal(t, "1K", qwenImageTier(2250000))
	assert.Equal(t, "2K", qwenImageTier(2250001))
	reserved := relaycommon.MediaUsage{Inputs: common.GetPointer(0), Images: []string{"2K", "2K"}}
	var response AliResponse
	require.NoError(t, common.UnmarshalJsonStr(`{"output":{"choices":[{"message":{"content":[{"image":"https://example.org/a"},{"image":"https://example.org/b"},{"image":"https://example.org/a"}]}}]},"usage":{"input_image_count":0,"output_image_count":2,"input_image_type":"qima_input_1k","output_image_type":"qima_output_1k","output_width":1500,"output_height":1500}}`, &response))
	outputs := qwenOutputs(response.Output)
	require.Len(t, outputs, 2)
	u, err := qwenImageUsage(response.Usage, reserved, outputs)
	require.NoError(t, err)
	assert.Equal(t, []string{"1K", "1K"}, u.Images)
	response.Usage.OutputImageType = "qima_output_2k"
	_, err = qwenImageUsage(response.Usage, reserved, outputs)
	require.Error(t, err)
	_, err = qwenImageUsage(AliUsage{}, reserved, []dto.ImageData{})
	require.Error(t, err)
}

func TestQwenRequiredEvidenceFollowsSelectedRates(t *testing.T) {
	actual, err := qwenImageUsage(AliUsage{OutputImageCount: common.GetPointer(1)}, relaycommon.MediaUsage{Images: []string{"1K"}}, []dto.ImageData{{Url: "https://example.org/image"}})
	require.NoError(t, err)
	s := relaycommon.MediaBilling{Pricing: b.MediaPricing{Currency: "USD", Mode: b.MediaImage, Rates: []b.MediaRate{{Price: "0.02"}}}, Sale: 1, Time: 1, QuotaPerUSD: 500000}
	q, _, err := s.Quota(*actual)
	require.NoError(t, err)
	assert.Equal(t, 10000, q)
	s.Pricing.Rates[0].Resolution = "1K"
	_, _, err = s.Quota(*actual)
	require.Error(t, err)
	s.Pricing.Rates[0].Resolution = ""
	s.Pricing.Input = common.GetPointer("0.02")
	_, _, err = s.Quota(*actual)
	require.Error(t, err)
}
