package billing_setting

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetVideoBillingSettings(t *testing.T) {
	t.Helper()
	prevModes := GetBillingModeCopy()
	prevExprs := GetBillingExprCopy()
	prevVideos := GetVideoPricingCopy()
	billingSetting.BillingMode = make(map[string]string)
	billingSetting.BillingExpr = make(map[string]string)
	billingSetting.VideoPricing = make(map[string]VideoPricingConfig)
	t.Cleanup(func() {
		billingSetting.BillingMode = prevModes
		billingSetting.BillingExpr = prevExprs
		billingSetting.VideoPricing = prevVideos
	})
}

func TestVideoPricingDefaultsEmptyNoPresetPrices(t *testing.T) {
	assert.Empty(t, GetVideoPricingCopy())
	assert.False(t, HasValidVideoPricing("wan3.0-video"))
	assert.False(t, HasValidVideoPricing("wan3.0-video-720p"))
	assert.False(t, HasValidVideoPricing("happywan-video"))
}

func TestNormalizeVideoResolutionAndDimensions(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"480", "480P"}, {"480x832", "480P"}, {"624*624", "480P"},
		{"720p", "720P"}, {"960*960", "720P"}, {"1088*832", "720P"},
		{"1080", "1080P"}, {"1440x1440", "1080P"}, {"2520x1080", "1080P"},
		{"3840x2160", "4K"}, {"4K", "4K"}, {"2160", "4K"}, {"", ""},
	} {
		got, ok := NormalizeVideoResolution(tc.raw)
		assert.Equal(t, tc.want != "", ok, "raw=%q", tc.raw)
		assert.Equal(t, tc.want, got, "raw=%q", tc.raw)
	}
}

func TestResolveVideoPricingSnapshotAliasSafety(t *testing.T) {
	resetVideoBillingSettings(t)
	for _, tc := range []struct {
		model         string
		output, input float64
	}{
		{"wan3.0-video-480p", .05, .02},
		{"wan3.0-video-720p", .10, .04},
		{"wan3.0-video-1080p", .20, .08},
		{"happywan-480p", .06, .03},
	} {
		billingSetting.BillingMode[tc.model] = BillingModeVideoPerSecond
		billingSetting.VideoPricing[tc.model] = VideoPricingConfig{
			OutputPricePerSecond: lo.ToPtr(tc.output), InputVideoPricePerSecond: lo.ToPtr(tc.input),
		}
	}
	base := "wan3.0-video-prime"
	billingSetting.BillingMode[base] = BillingModeVideoPerSecond
	billingSetting.VideoPricing[base] = VideoPricingConfig{
		Resolutions: map[string]VideoPerSecondRate{"1080p": {OutputPricePerSecond: .28, InputVideoPricePerSecond: .12}},
	}
	for _, tc := range []struct {
		model, resolution string
		output, input     float64
	}{
		{"wan3.0-video-480p", "480P", .05, .02},
		{"wan3.0-video-480p", "720P", .10, .04},
		{"wan3.0-video-480p", "1080P", .20, .08},
		{"happywan-480p", "480P", .06, .03},
		{"happywan-480p", "720P", 0, 0},
		{"happywan-480p", "1080P", 0, 0},
		{base, "1920*1080", .28, .12},
	} {
		snapshot, ok := ResolveVideoPricingSnapshot(tc.model)
		require.True(t, ok)
		rate, ok := snapshot.RateForResolution(tc.resolution)
		assert.Equal(t, tc.output > 0, ok, "%s %s", tc.model, tc.resolution)
		assert.Equal(t, VideoPerSecondRate{OutputPricePerSecond: tc.output, InputVideoPricePerSecond: tc.input}, rate)
	}
}

func TestValidateVideoPricingJSON(t *testing.T) {
	require.Error(t, ValidateVideoPricingJSON(`{"x":{"currency":"CNY","resolutions":{"720P":{"output_price_per_second":0.6}}}}`))
	require.NoError(t, ValidateVideoPricingJSON(`{"x":{"currency":"CNY","resolutions":{"720P":{"output_price_per_second":0.6,"input_video_price_per_second":0}}}}`))
	require.NoError(t, ValidateVideoPricingJSON(`{}`))
	require.NoError(t, ValidateVideoPricingJSON(`{"wan3.0-video":{"resolutions":{"720P":{"output_price_per_second":0.12,"input_video_price_per_second":0.06}}}}`))
	require.NoError(t, ValidateVideoPricingJSON(`{"wan3.0-video-720p":{"output_price_per_second":0.12,"input_video_price_per_second":0}}`))

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"empty config", `{"wan3.0-video":{}}`},
		{"partial default rate", `{"wan3.0-video":{"output_price_per_second":0.1}}`},
		{"negative output price", `{"wan3.0-video":{"output_price_per_second":-0.1,"input_video_price_per_second":0.05}}`},
		{"negative input price", `{"wan3.0-video":{"resolutions":{"720P":{"output_price_per_second":0.1,"input_video_price_per_second":-0.05}}}}`},
		{"unsupported resolution", `{"wan3.0-video":{"resolutions":{"8K":{"output_price_per_second":0.5,"input_video_price_per_second":0.2}}}}`},
		{"duplicate normalized resolution", `{"wan3.0-video":{"resolutions":{"720p":{"output_price_per_second":0.1,"input_video_price_per_second":0.05},"720P":{"output_price_per_second":0.2,"input_video_price_per_second":0.1}}}}`},
		{"excessive price", `{"wan3.0-video":{"output_price_per_second":10001,"input_video_price_per_second":0}}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, ValidateVideoPricingJSON(tc.raw))
		})
	}
}

func TestCalculateVideoPerSecondQuotaFractionalSeconds(t *testing.T) {
	rate := VideoPerSecondRate{
		OutputPricePerSecond:     0.12,
		InputVideoPricePerSecond: 0.06,
	}

	// Output only (no input video): 5.25s * $0.12 = $0.63; * 500,000 * 0.8 = 252,000
	quota, clamp, err := CalculateVideoPerSecondQuota(5.25, 99, false, rate, 0.8)
	require.NoError(t, err)
	assert.Nil(t, clamp)
	assert.Equal(t, 252000, quota)

	// Output + input reference video with fractional seconds:
	// 5.25s * $0.12 ($0.63) + 4.35s * $0.06 ($0.261) = $0.891; * 500,000 * 0.8 = 356,400
	quota, clamp, err = CalculateVideoPerSecondQuota(5.25, 4.35, true, rate, 0.8)
	require.NoError(t, err)
	assert.Nil(t, clamp)
	assert.Equal(t, 356400, quota)

	// Rejects invalid / negative / NaN durations
	_, _, err = CalculateVideoPerSecondQuota(0, 0, false, rate, 1)
	require.Error(t, err)
	_, _, err = CalculateVideoPerSecondQuota(-1, 0, false, rate, 1)
	require.Error(t, err)
	_, _, err = CalculateVideoPerSecondQuota(5, math.NaN(), true, rate, 1)
	require.Error(t, err)

	// Saturation clamp on absurdly large quota instead of negative wraparound
	origQPU := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = origQPU })
	quota, clamp, err = CalculateVideoPerSecondQuota(3600, 3600, true, VideoPerSecondRate{
		OutputPricePerSecond:     10000,
		InputVideoPricePerSecond: 10000,
	}, 10)
	require.NoError(t, err)
	require.NotNil(t, clamp)
	assert.Equal(t, common.MaxQuota, quota)
	assert.Equal(t, common.QuotaClampOverflow, clamp.Kind)

	// ValidateBillingModeJSON accepts video_per_second and rejects unknown
	require.NoError(t, ValidateBillingModeJSON(`{"m1":"video_per_second","m2":"tiered_expr","m3":"ratio"}`))
	require.Error(t, ValidateBillingModeJSON(`{"m1":"unknown_mode"}`))

	// Ensure VideoPricingConfig.Clone deep-copies pointers and maps
	orig := VideoPricingConfig{
		OutputPricePerSecond:     lo.ToPtr(0.1),
		InputVideoPricePerSecond: lo.ToPtr(0.05),
		Resolutions:              map[string]VideoPerSecondRate{"720p": rate},
	}
	cloned := orig.Clone()
	*cloned.OutputPricePerSecond = 0.9
	assert.Equal(t, 0.1, *orig.OutputPricePerSecond)
	assert.Contains(t, cloned.Resolutions, "720P")
}

func TestVideoCNYFrozenPricing(t *testing.T) {
	resetVideoBillingSettings(t)
	prevFX, prevUnit := operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() { operation_setting.USDExchangeRate, common.QuotaPerUnit = prevFX, prevUnit })
	operation_setting.USDExchangeRate, common.QuotaPerUnit = 7, 500000
	const name = "happywan-720p"
	billingSetting.BillingMode[name] = BillingModeVideoPerSecond
	billingSetting.BillingMode["happywan-480p"] = BillingModeVideoPerSecond
	billingSetting.VideoPricing[name] = VideoPricingConfig{Currency: "CNY", Resolutions: map[string]VideoPerSecondRate{"720P": {OutputPricePerSecond: .6, InputVideoPricePerSecond: .36}}}
	billingSetting.VideoPricing["happywan-480p"] = VideoPricingConfig{OutputPricePerSecond: lo.ToPtr(.1), InputVideoPricePerSecond: lo.ToPtr(0.0)}
	pub, ok := USDVideoPricing(name)
	require.True(t, ok)
	assert.InDelta(t, .6/7, pub.Resolutions["720P"].OutputPricePerSecond, 1e-14)
	snap, ok := ResolveVideoPricingSnapshot(name)
	require.True(t, ok)
	operation_setting.USDExchangeRate = 8
	data, err := common.Marshal(snap)
	require.NoError(t, err)
	var frozen VideoPricingSnapshot
	require.NoError(t, common.Unmarshal(data, &frozen))
	rate, ok := frozen.RateForResolution("720P")
	require.True(t, ok)
	assert.Equal(t, .6, rate.OutputPricePerSecond)
	q, clamp, err := CalculateVideoPerSecondQuota(35, 0, false, rate, .65)
	require.NoError(t, err)
	assert.Nil(t, clamp)
	assert.Equal(t, 975000, q)
	q, _, err = CalculateVideoPerSecondQuota(5, 2.5, true, rate, .65)
	require.NoError(t, err)
	assert.Equal(t, 181071, q)
	usd, ok := frozen.RateForResolution("480P")
	require.True(t, ok)
	q, _, err = CalculateVideoPerSecondQuota(5, 0, false, usd, 1)
	require.NoError(t, err)
	assert.Equal(t, 250000, q)
	for _, fx := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		operation_setting.USDExchangeRate = fx
		_, ok = ResolveVideoPricingSnapshot(name)
		assert.False(t, ok)
		rate.CNYPerUSD = fx
		_, _, err = CalculateVideoPerSecondQuota(5, 0, false, rate, 1)
		assert.Error(t, err)
	}
	assert.Error(t, ValidateVideoPricingJSON(`{"x":{"currency":"EUR","output_price_per_second":1,"input_video_price_per_second":0}}`))
	assert.Error(t, ValidateVideoPricingJSON(`{"x":{"resolutions":{"720P":{"cny_per_usd":99,"output_price_per_second":1}}}}`))
}
