package billing_setting

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMediaPricingPublicNames(t *testing.T) {
	const prices = `{"A":{"mode":"image","currency":"CNY","rates":[{"price":"0.080"}]},"B":{"mode":"image","currency":"CNY","input":"0.05","rates":[{"resolution":"1K","price":"0"},{"resolution":"2K","price":"0.16"}]}}`
	p, err := ParseMediaPricing(prices)
	require.NoError(t, err)
	assert.Equal(t, "0.080", p["A"].Rates[0].Price)
	assert.Equal(t, "0", p["B"].Rates[0].Price)
	for _, invalid := range []string{
		`{"mode":"image","currency":"CNY","rates":[{}]}`,
		`{"mode":"image","currency":"CNY","input":"-1"}`,
		`{"mode":"image","currency":"CNY","rates":[{"price":"1e99"}]}`,
		`{"mode":"image","currency":"CNY","rates":[{"price":"1"},{"resolution":"2K","price":"0"}]}`,
		`{"mode":"video_tokens","currency":"USD","rates":[{"price":"1","reference":true},{"price":"0","resolution":"4K"}]}`,
		`{"mode":"output_seconds","currency":"CNY","rates":[{"price":"1","hdr":true,"hdr_extra":"1"}]}`,
		`{"mode":"video_tokens","currency":"CNY","rates":[{"price":"0","input":"10"}]}`,
		`{"mode":"io_seconds","currency":"CNY","rates":[{"price":"0"}]}`,
		`{"mode":"image","currency":"USD","rates":[{"price":"1","typo":true}]}`,
	} {
		_, err := ParseMediaPricing(`{"A":` + invalid + `}`)
		require.Error(t, err, invalid)
	}
}
