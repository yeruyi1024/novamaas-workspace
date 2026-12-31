package volcengine

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedreamMeteredImages(t *testing.T) {
	const name = "doubao-seedream-5-5"
	p := b.MediaPricing{Mode: b.MediaImage, Currency: "CNY", Input: common.GetPointer("0.05"), Rates: []b.MediaRate{{Layer: true, Resolution: "1.5K", Price: "0.13"}, {Layer: true, Resolution: "2K", Price: "0.23"}}}
	reserved, err := SeedreamReservation(name, p, []byte(`{"model":"doubao-seedream-5-5","image":"ref","size":"auto","layer_decomposition":true,"layer_decomposition_options":{"max_images":3}}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"2K", "2K", "2K"}, reserved.Images)
	u, err := SeedreamUsage(name, reserved, []byte(`{"usage":{"generated_images":2,"input_images":1},"data":[{"size":"1536x1536","url":"a","b64_json":"b"},{"size":"2048x2048","url":"c"},{"b64_json":"b"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"1.5K", "2K"}, u.Images)
	s := relaycommon.MediaBilling{Pricing: p, QuotaPerUSD: 500000, CNYPerUSD: 7, Sale: 1, Time: 1}
	q, _, err := s.Quota(*u)
	require.NoError(t, err)
	assert.Equal(t, 29286, q)
	for _, raw := range []string{`{"model":"doubao-seedream-5-5","layer_decomposition":true}`, `{"model":"doubao-seedream-5-5","image":"a","layer_decomposition":true,"layer_decomposition_options":{"max_images":101}}`, `{"model":"doubao-seedream-5-5","size":"auto"}`} {
		_, err = SeedreamReservation(name, p, []byte(raw))
		require.Error(t, err)
	}
	p = b.MediaPricing{Mode: b.MediaImage, Currency: "CNY", Rates: []b.MediaRate{{Price: "0.20"}}}
	reserved, err = SeedreamReservation("seedream-4-0", p, []byte(`{"model":"seedream-4-0","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":3}}`))
	require.NoError(t, err)
	u, err = SeedreamUsage("seedream-4-0", reserved, []byte(`{"usage":{"generated_images":1},"data":[{"error":{"code":"filtered"}},{"url":"b"}]}`))
	require.NoError(t, err)
	require.Len(t, u.Images, 1)
	assert.Nil(t, u.Inputs)
}
