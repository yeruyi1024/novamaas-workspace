package billing_setting

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

const maxVideoPricePerSecondUSD = 10000.0

var canonicalVideoResolutions = []string{"480P", "720P", "1080P", "4K", "4K HDR"}

var presetSizeResolutionMap = map[string]string{
	"3840*2160": "4K", "4096*2160": "4K", "3336*2502": "4K", "2880*2880": "4K", "2502*3336": "4K", "2160*3840": "4K", "4410*1890": "4K",
	"832*480":   "480P",
	"480*832":   "480P",
	"624*624":   "480P",
	"1280*720":  "720P",
	"720*1280":  "720P",
	"960*960":   "720P",
	"1088*832":  "720P",
	"832*1088":  "720P",
	"1920*1080": "1080P",
	"1080*1920": "1080P",
	"1440*1440": "1080P",
	"1632*1248": "1080P",
	"1248*1632": "1080P",
}

// VideoPerSecondRate defines customer-facing per-second prices for a single resolution tier.
type VideoPerSecondRate struct {
	// Snapshot only. Empty currency on legacy tasks means USD.
	Currency                 string  `json:"currency,omitempty"`
	CNYPerUSD                float64 `json:"cny_per_usd,omitempty"`
	OutputPricePerSecond     float64 `json:"output_price_per_second"`
	InputVideoPricePerSecond float64 `json:"input_video_price_per_second"`
}

// VideoPricingConfig configures per-second video billing for a public model.
// Operators can configure per-resolution tiers (480P / 720P / 1080P) and/or a flat rate.
type VideoPricingConfig struct {
	Currency                 string                        `json:"currency,omitempty"`
	OutputPricePerSecond     *float64                      `json:"output_price_per_second,omitempty"`
	InputVideoPricePerSecond *float64                      `json:"input_video_price_per_second,omitempty"`
	Resolutions              map[string]VideoPerSecondRate `json:"resolutions,omitempty"`
}

// VideoPricingSnapshot freezes resolved per-second rates for a task at submit time.
type VideoPricingSnapshot struct {
	ModelName string                        `json:"model_name"`
	Rates     map[string]VideoPerSecondRate `json:"rates,omitempty"`
	Default   *VideoPerSecondRate           `json:"default,omitempty"`
}

func (c VideoPricingConfig) HasFlatRate() bool {
	return c.OutputPricePerSecond != nil && c.InputVideoPricePerSecond != nil
}

func (c VideoPricingConfig) FlatRate() VideoPerSecondRate {
	if !c.HasFlatRate() {
		return VideoPerSecondRate{}
	}
	return VideoPerSecondRate{
		Currency:                 c.Currency,
		OutputPricePerSecond:     *c.OutputPricePerSecond,
		InputVideoPricePerSecond: *c.InputVideoPricePerSecond,
	}
}

func (c VideoPricingConfig) Clone() VideoPricingConfig {
	cloned := VideoPricingConfig{Currency: c.Currency}
	if c.OutputPricePerSecond != nil {
		v := *c.OutputPricePerSecond
		cloned.OutputPricePerSecond = &v
	}
	if c.InputVideoPricePerSecond != nil {
		v := *c.InputVideoPricePerSecond
		cloned.InputVideoPricePerSecond = &v
	}
	if len(c.Resolutions) > 0 {
		cloned.Resolutions = make(map[string]VideoPerSecondRate, len(c.Resolutions))
		for k, v := range c.Resolutions {
			if norm, ok := NormalizeVideoResolution(k); ok {
				cloned.Resolutions[norm] = v
			} else {
				cloned.Resolutions[k] = v
			}
		}
	}
	return cloned
}

func (c VideoPricingConfig) IsValid() bool {
	return ValidateVideoPricingConfig(c) == nil
}

func GetVideoPricing(model string) (VideoPricingConfig, bool) {
	cfg, ok := billingSetting.VideoPricing[model]
	if !ok {
		return VideoPricingConfig{}, false
	}
	cloned := cfg.Clone()
	if !cloned.IsValid() {
		return VideoPricingConfig{}, false
	}
	return cloned, true
}

func GetVideoPricingCopy() map[string]VideoPricingConfig {
	result := make(map[string]VideoPricingConfig, len(billingSetting.VideoPricing))
	for model, cfg := range billingSetting.VideoPricing {
		result[model] = cfg.Clone()
	}
	return result
}

func HasValidVideoPricing(model string) bool {
	if GetBillingMode(model) != BillingModeVideoPerSecond {
		return false
	}
	_, ok := GetVideoPricing(model)
	return ok
}

// VideoSR returns the numeric resolution reported by DashScope.
func VideoSR(resolution string) int {
	if resolution == "4K" || resolution == "4K HDR" {
		return 2160
	}
	sr, _ := strconv.Atoi(strings.TrimSuffix(resolution, "P"))
	return sr
}

// NormalizeVideoResolution normalizes resolution strings, numeric SR values ("720"),
// and pixel sizes ("1280*720", "1280x720") into canonical "480P" / "720P" / "1080P".
func NormalizeVideoResolution(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	normalizedSize := strings.ReplaceAll(lower, "x", "*")
	if res, ok := presetSizeResolutionMap[normalizedSize]; ok {
		return res, true
	}
	if strings.Contains(normalizedSize, "*") {
		parts := strings.Split(normalizedSize, "*")
		if len(parts) != 2 {
			return "", false
		}
		w, errW := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 32)
		h, errH := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 32)
		if errW != nil || errH != nil || w == 0 || h == 0 {
			return "", false
		}
		return ResolutionFromDimensions(uint32(w), uint32(h))
	}
	upper := strings.ToUpper(trimmed)
	switch upper {
	case "480", "480P":
		return "480P", true
	case "720", "720P":
		return "720P", true
	case "4K HDR":
		return "4K HDR", true
	case "4K", "2160", "2160P":
		return "4K", true
	case "1080", "1080P":
		return "1080P", true
	default:
		return "", false
	}
}

// ResolutionFromDimensions classifies video pixel dimensions into Wan 3.0 / HappyWan
// resolution tiers by exact preset match first, then pixel area buckets.
func ResolutionFromDimensions(width, height uint32) (string, bool) {
	if width == 0 || height == 0 {
		return "", false
	}
	key := fmt.Sprintf("%d*%d", width, height)
	if res, ok := presetSizeResolutionMap[key]; ok {
		return res, true
	}
	area := uint64(width) * uint64(height)
	switch {
	case area <= 650_000:
		return "480P", true
	case area <= 1_450_000:
		return "720P", true
	case area <= 2_800_000:
		return "1080P", true
	default:
		return "", false
	}
}

// InferResolutionFromModelName checks whether a public model name carries an explicit
// resolution alias suffix such as "-480p", "_720p", or "-1080p".
func InferResolutionFromModelName(modelName string) (resolution, prefix, sep string, ok bool) {
	trimmed := strings.TrimSpace(modelName)
	lower := strings.ToLower(trimmed)
	for _, tier := range []struct {
		suffix     string
		resolution string
	}{
		{"-480p", "480P"},
		{"_480p", "480P"},
		{"-720p", "720P"},
		{"_720p", "720P"},
		{"-4k", "4K"},
		{"_4k", "4K"},
		{"-1080p", "1080P"},
		{"_1080p", "1080P"},
	} {
		if strings.HasSuffix(lower, tier.suffix) && len(trimmed) > len(tier.suffix) {
			return tier.resolution, trimmed[:len(trimmed)-len(tier.suffix)], tier.suffix[:1], true
		}
	}
	return "", "", "", false
}

// ResolveVideoPricingSnapshot resolves the frozen per-second pricing table for originModel.
// For resolution-suffixed public aliases (e.g. wan3.0-video-480p), a flat rate on the alias
// only applies to its own resolution tier (480P), never silently to 720P/1080P; other tiers
// are resolved from explicit Resolutions entries, sibling aliases (wan3.0-video-720p/1080p),
// or the base model (wan3.0-video) if configured in video_per_second mode.
func ResolveVideoPricingSnapshot(originModel string) (*VideoPricingSnapshot, bool) {
	// Keep alias lookups and FX consistent with option updates.
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if GetBillingMode(originModel) != BillingModeVideoPerSecond {
		return nil, false
	}
	cfg, ok := GetVideoPricing(originModel)
	if !ok {
		return nil, false
	}

	snapshot := &VideoPricingSnapshot{
		ModelName: originModel,
		Rates:     make(map[string]VideoPerSecondRate, len(canonicalVideoResolutions)),
	}
	for res, rate := range cfg.Resolutions {
		if norm, valid := NormalizeVideoResolution(res); valid {
			rate.Currency = cfg.Currency
			snapshot.Rates[norm] = rate
		}
	}

	aliasTier, prefix, sep, hasAlias := InferResolutionFromModelName(originModel)
	if hasAlias {
		if cfg.HasFlatRate() {
			if _, exists := snapshot.Rates[aliasTier]; !exists {
				snapshot.Rates[aliasTier] = cfg.FlatRate()
			}
		}
		for _, tier := range canonicalVideoResolutions {
			if _, exists := snapshot.Rates[tier]; exists {
				continue
			}
			if rate, found := lookupSiblingOrBaseTierRate(prefix, sep, tier); found {
				snapshot.Rates[tier] = rate
			}
		}
	} else if cfg.HasFlatRate() {
		flat := cfg.FlatRate()
		snapshot.Default = &flat
	}

	if len(snapshot.Rates) == 0 && snapshot.Default == nil {
		return nil, false
	}
	// Tiers can originate from aliases priced in different currencies.
	fx := operation_setting.ModelExchangeRate()
	for tier, rate := range snapshot.Rates {
		if rate.Currency == "CNY" {
			if !validVideoFX(fx) {
				return nil, false
			}
			rate.CNYPerUSD = fx
			snapshot.Rates[tier] = rate
		}
	}
	if snapshot.Default != nil && snapshot.Default.Currency == "CNY" {
		if !validVideoFX(fx) {
			return nil, false
		}
		snapshot.Default.CNYPerUSD = fx
	}
	return snapshot, true
}

func lookupSiblingOrBaseTierRate(prefix, sep, tier string) (VideoPerSecondRate, bool) {
	// Both 4K tariffs share the same model alias.
	suffix := strings.TrimSuffix(tier, " HDR")
	candidates := []string{prefix + sep + strings.ToLower(suffix), prefix + sep + suffix}
	for _, sibling := range candidates {
		if GetBillingMode(sibling) != BillingModeVideoPerSecond {
			continue
		}
		sibCfg, ok := GetVideoPricing(sibling)
		if !ok {
			continue
		}
		if rate, exists := sibCfg.Resolutions[tier]; exists {
			rate.Currency = sibCfg.Currency
			return rate, true
		}
		if tier != "4K HDR" && sibCfg.HasFlatRate() {
			return sibCfg.FlatRate(), true
		}
	}
	if GetBillingMode(prefix) == BillingModeVideoPerSecond {
		if baseCfg, ok := GetVideoPricing(prefix); ok {
			if rate, exists := baseCfg.Resolutions[tier]; exists {
				rate.Currency = baseCfg.Currency
				return rate, true
			}
			if tier != "4K" && tier != "4K HDR" && baseCfg.HasFlatRate() {
				return baseCfg.FlatRate(), true
			}
		}
	}
	return VideoPerSecondRate{}, false
}

func (s *VideoPricingSnapshot) RateForResolution(resolution string) (VideoPerSecondRate, bool) {
	if s == nil {
		return VideoPerSecondRate{}, false
	}
	norm, ok := NormalizeVideoResolution(resolution)
	if !ok {
		return VideoPerSecondRate{}, false
	}
	if rate, exists := s.Rates[norm]; exists {
		return rate, true
	}
	if s.Default != nil && norm != "4K" && norm != "4K HDR" {
		return *s.Default, true
	}
	return VideoPerSecondRate{}, false
}

func (s *VideoPricingSnapshot) HasPositiveInputVideoRate() bool {
	if s == nil {
		return false
	}
	if s.Default != nil && s.Default.InputVideoPricePerSecond > 0 {
		return true
	}
	for _, rate := range s.Rates {
		if rate.InputVideoPricePerSecond > 0 {
			return true
		}
	}
	return false
}

func (s *VideoPricingSnapshot) IsCompletelyFree() bool {
	if s == nil {
		return false
	}
	if s.Default != nil && (s.Default.OutputPricePerSecond > 0 || s.Default.InputVideoPricePerSecond > 0) {
		return false
	}
	for _, rate := range s.Rates {
		if rate.OutputPricePerSecond > 0 || rate.InputVideoPricePerSecond > 0 {
			return false
		}
	}
	return true
}

func validateRateValue(field string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("%s must be a finite number", field)
	}
	if value < 0 {
		return fmt.Errorf("%s cannot be negative", field)
	}
	if value > maxVideoPricePerSecondUSD {
		return fmt.Errorf("%s exceeds maximum allowed price (%g)", field, maxVideoPricePerSecondUSD)
	}
	return nil
}

func ValidateVideoPricingConfig(cfg VideoPricingConfig) error {
	if cfg.Currency != "" && cfg.Currency != "USD" && cfg.Currency != "CNY" {
		return fmt.Errorf("unsupported video currency %q", cfg.Currency)
	}
	hasOut := cfg.OutputPricePerSecond != nil
	hasIn := cfg.InputVideoPricePerSecond != nil
	if hasOut != hasIn {
		return fmt.Errorf("output_price_per_second and input_video_price_per_second must both be set when using a default rate")
	}
	if hasOut {
		if err := validateRateValue("output_price_per_second", *cfg.OutputPricePerSecond); err != nil {
			return err
		}
		if err := validateRateValue("input_video_price_per_second", *cfg.InputVideoPricePerSecond); err != nil {
			return err
		}
	}
	seenResolutions := make(map[string]struct{}, len(cfg.Resolutions))
	for rawRes, rate := range cfg.Resolutions {
		if rate.Currency != "" || rate.CNYPerUSD != 0 {
			return fmt.Errorf("set currency at model level only")
		}
		norm, ok := NormalizeVideoResolution(rawRes)
		if !ok {
			return fmt.Errorf("unsupported video resolution %q (expected 480P, 720P, 1080P, 4K, or 4K HDR)", rawRes)
		}
		if _, dup := seenResolutions[norm]; dup {
			return fmt.Errorf("duplicate video resolution %s", norm)
		}
		seenResolutions[norm] = struct{}{}
		if err := validateRateValue(norm+".output_price_per_second", rate.OutputPricePerSecond); err != nil {
			return err
		}
		if err := validateRateValue(norm+".input_video_price_per_second", rate.InputVideoPricePerSecond); err != nil {
			return err
		}
	}
	if !hasOut && len(cfg.Resolutions) == 0 {
		return fmt.Errorf("video pricing requires a default rate or at least one resolution rate")
	}
	return nil
}

func ValidateVideoPricingJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var parsed map[string]VideoPricingConfig
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
		return fmt.Errorf("invalid video_pricing JSON: %w", err)
	}
	// Legacy USD tiers allow an omitted price to mean zero. CNY rates
	// require both values, including an explicit zero for a free component.
	var explicit map[string]struct {
		Resolutions map[string]struct {
			Output *float64 `json:"output_price_per_second"`
			Input  *float64 `json:"input_video_price_per_second"`
		} `json:"resolutions"`
	}
	for modelName, cfg := range parsed {
		if cfg.Currency == "CNY" && len(cfg.Resolutions) > 0 {
			if explicit == nil {
				if err := common.UnmarshalJsonStr(trimmed, &explicit); err != nil {
					return fmt.Errorf("invalid CNY pricing: %w", err)
				}
			}
			for tier := range cfg.Resolutions {
				r := explicit[modelName].Resolutions[tier]
				if r.Output == nil || r.Input == nil {
					return fmt.Errorf("video_pricing[%s] %s requires both CNY rates", modelName, tier)
				}
			}
		}
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("video_pricing contains an empty model name")
		}
		if err := ValidateVideoPricingConfig(cfg); err != nil {
			return fmt.Errorf("video_pricing[%s]: %w", modelName, err)
		}
	}
	return nil
}

func ValidateBillingModeJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var parsed map[string]string
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
		return fmt.Errorf("invalid billing_mode JSON: %w", err)
	}
	for modelName, mode := range parsed {
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("billing_mode contains an empty model name")
		}
		switch mode {
		case "", BillingModeRatio, BillingModeTieredExpr, BillingModeVideoPerSecond:
		default:
			return fmt.Errorf("billing_mode[%s]: unsupported billing mode %q", modelName, mode)
		}
	}
	return nil
}

func validVideoFX(fx float64) bool {
	return fx > 0 && !math.IsInf(fx, 0) && !math.IsInf(maxVideoPricePerSecondUSD/fx, 0)
}

// USDVideoPricing keeps the public pricing API in USD. Never use these
// display values for billing or write them back into the original config.
func USDVideoPricing(model string) (VideoPricingConfig, bool) {
	cfg, ok := GetVideoPricing(model)
	if !ok || cfg.Currency != "CNY" {
		return cfg, ok
	}
	fx := operation_setting.ModelExchangeRate()
	if !validVideoFX(fx) {
		return VideoPricingConfig{}, false
	}
	cfg.Currency = ""
	if cfg.HasFlatRate() {
		*cfg.OutputPricePerSecond /= fx
		*cfg.InputVideoPricePerSecond /= fx
	}
	for tier, rate := range cfg.Resolutions {
		rate.OutputPricePerSecond /= fx
		rate.InputVideoPricePerSecond /= fx
		cfg.Resolutions[tier] = rate
	}
	return cfg, true
}

// OutputUSD is the compatibility model_price field for logs and reporting.
func (r VideoPerSecondRate) OutputUSD() float64 {
	if r.Currency == "CNY" && validVideoFX(r.CNYPerUSD) {
		return r.OutputPricePerSecond / r.CNYPerUSD
	}
	return r.OutputPricePerSecond
}

func (r VideoPerSecondRate) Symbol() string {
	if r.Currency == "CNY" {
		return "¥"
	}
	return "$"
}

// CalculateVideoPerSecondQuota computes exact quota for output + optional input reference video
// seconds using decimal arithmetic and half-away-from-zero rounding with saturation auditing.
func CalculateVideoPerSecondQuota(
	outputSeconds float64,
	inputVideoSeconds float64,
	hasInputVideo bool,
	rate VideoPerSecondRate,
	groupRatio float64,
) (int, *common.QuotaClamp, error) {
	if math.IsNaN(outputSeconds) || math.IsInf(outputSeconds, 0) || outputSeconds <= 0 {
		return 0, nil, fmt.Errorf("invalid output video duration: %v", outputSeconds)
	}
	if hasInputVideo {
		if math.IsNaN(inputVideoSeconds) || math.IsInf(inputVideoSeconds, 0) || inputVideoSeconds < 0 {
			return 0, nil, fmt.Errorf("invalid input video duration: %v", inputVideoSeconds)
		}
	}
	if err := validateRateValue("output_price_per_second", rate.OutputPricePerSecond); err != nil {
		return 0, nil, err
	}
	if err := validateRateValue("input_video_price_per_second", rate.InputVideoPricePerSecond); err != nil {
		return 0, nil, err
	}
	if math.IsNaN(groupRatio) || math.IsInf(groupRatio, 0) || groupRatio < 0 {
		return 0, nil, fmt.Errorf("invalid group ratio: %v", groupRatio)
	}

	outputAmount := decimal.NewFromFloat(outputSeconds).Mul(decimal.NewFromFloat(rate.OutputPricePerSecond))
	inputAmount := decimal.Zero
	if hasInputVideo && inputVideoSeconds > 0 {
		inputAmount = decimal.NewFromFloat(inputVideoSeconds).Mul(decimal.NewFromFloat(rate.InputVideoPricePerSecond))
	}
	totalQuota := outputAmount.Add(inputAmount).
		Mul(decimal.NewFromFloat(common.QuotaPerUnit)).
		Mul(decimal.NewFromFloat(groupRatio))

	switch rate.Currency {
	case "CNY":
		if !validVideoFX(rate.CNYPerUSD) {
			return 0, nil, fmt.Errorf("invalid frozen CNY exchange rate")
		}
		// Round only the final wallet units, never the USD unit price.
		totalQuota = totalQuota.DivRound(decimal.NewFromFloat(rate.CNYPerUSD), 0)
	case "", "USD":
		if rate.CNYPerUSD != 0 {
			return 0, nil, fmt.Errorf("unexpected exchange rate for USD")
		}
	default:
		return 0, nil, fmt.Errorf("invalid video billing currency")
	}
	quota, clamp := common.QuotaFromDecimalChecked(totalQuota)
	return quota, clamp, nil
}
