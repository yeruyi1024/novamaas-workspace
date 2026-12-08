package billing_setting

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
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
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"480p", "480P", true},
		{"480P", "480P", true},
		{"480", "480P", true},
		{"832*480", "480P", true},
		{"480x832", "480P", true},
		{"624*624", "480P", true},
		{"720p", "720P", true},
		{"720", "720P", true},
		{"1280x720", "720P", true},
		{"960*960", "720P", true},
		{"1088*832", "720P", true},
		{"1080p", "1080P", true},
		{"1080", "1080P", true},
		{"1920*1080", "1080P", true},
		{"1440x1440", "1080P", true},
		{"1632*1248", "1080P", true},
		{"2520x1080", "1080P", true},
		{"3840x2160", "", false},
		{"4K", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeVideoResolution(tc.raw)
		assert.Equal(t, tc.ok, ok, "raw=%q", tc.raw)
		assert.Equal(t, tc.want, got, "raw=%q", tc.raw)
	}
}

func TestResolveVideoPricingSnapshotAliasSafety(t *testing.T) {
	resetVideoBillingSettings(t)

	cfg := config.GlobalConfig.Get("billing_setting")
	require.NotNil(t, cfg)
	require.NoError(t, config.UpdateConfigFromMap(cfg, map[string]string{
		"billing_mode": `{
			"wan3.0-video-480p": "video_per_second",
			"wan3.0-video-720p": "video_per_second",
			"wan3.0-video-1080p": "video_per_second",
			"happywan-480p": "video_per_second",
			"wan3.0-video-prime": "video_per_second"
		}`,
		"video_pricing": `{
			"wan3.0-video-480p": {"output_price_per_second": 0.05, "input_video_price_per_second": 0.02},
			"wan3.0-video-720p": {"output_price_per_second": 0.10, "input_video_price_per_second": 0.04},
			"wan3.0-video-1080p": {"output_price_per_second": 0.20, "input_video_price_per_second": 0.08},
			"happywan-480p": {"output_price_per_second": 0.06, "input_video_price_per_second": 0.03},
			"wan3.0-video-prime": {
				"resolutions": {
					"480p": {"output_price_per_second": 0.07, "input_video_price_per_second": 0.03},
					"720P": {"output_price_per_second": 0.14, "input_video_price_per_second": 0.06},
					"1080p": {"output_price_per_second": 0.28, "input_video_price_per_second": 0.12}
				}
			}
		}`,
	}))

	// 1. Resolution alias with configured siblings resolves each actual resolution accurately
	snap480, ok := ResolveVideoPricingSnapshot("wan3.0-video-480p")
	require.True(t, ok)
	rate, ok := snap480.RateForResolution("480P")
	require.True(t, ok)
	assert.Equal(t, VideoPerSecondRate{OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02}, rate)
	rate, ok = snap480.RateForResolution("720P")
	require.True(t, ok)
	assert.Equal(t, VideoPerSecondRate{OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04}, rate)
	rate, ok = snap480.RateForResolution("1080P")
	require.True(t, ok)
	assert.Equal(t, VideoPerSecondRate{OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08}, rate)

	// 2. Resolution alias WITHOUT siblings must NOT silently undercharge 720P/1080P at 480P price
	snapHappy, ok := ResolveVideoPricingSnapshot("happywan-480p")
	require.True(t, ok)
	rate, ok = snapHappy.RateForResolution("480P")
	require.True(t, ok)
	assert.Equal(t, 0.06, rate.OutputPricePerSecond)
	_, ok = snapHappy.RateForResolution("720P")
	assert.False(t, ok, "480p alias must not fall back to 480P rate for 720P")
	_, ok = snapHappy.RateForResolution("1080P")
	assert.False(t, ok, "480p alias must not fall back to 480P rate for 1080P")

	// 3. Multi-resolution base model normalizes resolution keys
	snapPrime, ok := ResolveVideoPricingSnapshot("wan3.0-video-prime")
	require.True(t, ok)
	rate, ok = snapPrime.RateForResolution("1920*1080")
	require.True(t, ok)
	assert.Equal(t, VideoPerSecondRate{OutputPricePerSecond: 0.28, InputVideoPricePerSecond: 0.12}, rate)
}

func TestValidateVideoPricingJSON(t *testing.T) {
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
		{"unsupported resolution", `{"wan3.0-video":{"resolutions":{"4K":{"output_price_per_second":0.5,"input_video_price_per_second":0.2}}}}`},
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
