package common

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaQuotaTargets(t *testing.T) {
	two := 2
	image := MediaUsage{Inputs: &two, Images: []string{"2K"}}
	rule := b.MediaPricing{Mode: b.MediaImage, Currency: "CNY", Input: common.GetPointer("0.05"), Rates: []b.MediaRate{{Resolution: "1K", Price: "0.08"}, {Resolution: "2K", Price: "0.16"}}}
	snap := MediaBilling{Pricing: rule, QuotaPerUSD: 500000, CNYPerUSD: 7, Sale: 1, Time: 1}
	reserve, _, err := snap.Quota(MediaUsage{Inputs: &two, Images: []string{"2K", "2K", "2K"}})
	require.NoError(t, err)
	actual, _, err := snap.Quota(image)
	require.NoError(t, err)
	assert.Equal(t, 41429, reserve)
	assert.Equal(t, 18571, actual)
	assert.Equal(t, 22858, reserve-actual)
	snap.Pricing.FreeInputs = 1
	actual, _, err = snap.Quota(MediaUsage{Inputs: &two, Images: []string{"1K"}})
	require.NoError(t, err)
	assert.Equal(t, 9286, actual)

	for _, tc := range []struct {
		name, mode, currency, price, input, hdr string
		sale, time                              float64
		usage                                   MediaUsage
		want                                    int
	}{
		{"M01 CNY", b.MediaImage, "CNY", "0.70", "", "", 1, 1, image, 50000},
		{"M01 USD", b.MediaImage, "USD", "0.10", "", "", 1, 1, image, 50000},
		{"M02 below", b.MediaImage, "CNY", "0.0000069", "", "", 1, 1, image, 0},
		{"M02 half", b.MediaImage, "CNY", "0.000007", "", "", 1, 1, image, 1},
		{"M02 above", b.MediaImage, "CNY", "0.0000071", "", "", 1, 1, image, 1},
		{"M03 I01", b.MediaImage, "CNY", "0.08", "", "", 1, 1, image, 5714},
		{"M04", b.MediaImage, "CNY", "0.70", "", "", .8, .5, image, 20000},
		{"V01", b.MediaIO, "CNY", "0.40", "0.20", "", 1, 1, MediaUsage{InputSeconds: common.GetPointer(1.25), OutputSeconds: 2.5}, 89286},
		{"V02", b.MediaIO, "CNY", "0.50", "0.20", "", 1, 1, MediaUsage{InputSeconds: common.GetPointer(5.0), OutputSeconds: 10, BilledSeconds: 15}, 428571},
		{"V03", b.MediaBilled, "CNY", "0.90", "", "", 1, 1, MediaUsage{BilledSeconds: 20}, 1285714},
		{"V04", b.MediaBilled, "CNY", "0.90", "", "0.30", 1, 1, MediaUsage{BilledSeconds: 20, OutputSeconds: 10, HDR: common.GetPointer(true)}, 1500000},
		{"V05", b.MediaTokens, "CNY", "77", "", "", 1, 1, MediaUsage{Tokens: 100000, OutputSeconds: 10}, 550000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := b.MediaRate{Price: tc.price}
			if tc.input != "" {
				r.Input = &tc.input
			}
			if tc.hdr != "" {
				r.HDRExtra = &tc.hdr
			}
			s := MediaBilling{Pricing: b.MediaPricing{Mode: tc.mode, Currency: tc.currency, Rates: []b.MediaRate{r}}, Sale: tc.sale, Time: tc.time, QuotaPerUSD: 500000, CNYPerUSD: 7}
			got, clamp, err := s.Quota(tc.usage)
			require.NoError(t, err)
			assert.Nil(t, clamp)
			assert.Equal(t, tc.want, got)
		})
	}
	for _, u := range []MediaUsage{{Inputs: &two, Images: []string{"4K"}}, {Images: image.Images}, {Inputs: &two}, {Inputs: common.GetPointer(-1), Images: image.Images}} {
		_, _, err := snap.Quota(u)
		require.Error(t, err)
	}
	snap.CNYPerUSD = 0
	_, _, err = snap.Quota(image)
	require.Error(t, err)
	snap.CNYPerUSD = 7
	snap.Sale = math.Inf(1)
	_, _, err = snap.Quota(image)
	require.Error(t, err)
	snap.Sale = 1e20
	_, clamp, err := snap.Quota(image)
	require.Error(t, err)
	assert.NotNil(t, clamp)
}
