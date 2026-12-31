package common

import (
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/shopspring/decimal"
)

// MediaUsage contains normalized evidence, never URLs or client-supplied prices.
// Images has one entry per distinct successful output, empty tier for flat pricing.
type MediaUsage struct {
	FileSeconds   float64  `json:"file_seconds,omitempty"`
	Inputs        *int     `json:"inputs,omitempty"`
	Images        []string `json:"images,omitempty"`
	Layer         bool     `json:"layer,omitempty"`
	Resolution    string   `json:"resolution,omitempty"`
	Reference     *bool    `json:"reference,omitempty"`
	Audio         *bool    `json:"audio,omitempty"`
	HDR           *bool    `json:"hdr,omitempty"`
	InputSeconds  *float64 `json:"input_seconds,omitempty"`
	OutputSeconds float64  `json:"output_seconds,omitempty"`
	BilledSeconds float64  `json:"billed_seconds,omitempty"`
	Tokens        int      `json:"tokens,omitempty"`
	ServedModel   string   `json:"served_model,omitempty"`
}

type MediaBilling struct {
	Pricing     b.MediaPricing `json:"pricing"`
	Sale        float64        `json:"sale"`
	Time        float64        `json:"time"`
	QuotaPerUSD float64        `json:"quota_per_usd"`
	CNYPerUSD   float64        `json:"cny_per_usd,omitempty"`
	Reserved    MediaUsage     `json:"reserved"`
	Actual      *MediaUsage    `json:"actual,omitempty"`
	Status      string         `json:"status,omitempty"`
}

func matchesMediaCondition(want, actual *bool) bool {
	return want == nil || actual != nil && *want == *actual
}

func (u MediaUsage) rate(p b.MediaPricing, tier string) (b.MediaRate, error) {
	for _, r := range p.Rates {
		if r.Layer != u.Layer || r.Resolution != "" && r.Resolution != tier {
			continue
		}
		if matchesMediaCondition(r.Reference, u.Reference) && matchesMediaCondition(r.Audio, u.Audio) && matchesMediaCondition(r.HDR, u.HDR) {
			return r, nil
		}
	}
	return b.MediaRate{}, fmt.Errorf("no matching %s rate for delivered conditions (%s)", p.Mode, tier)
}

func (u MediaUsage) amount(p b.MediaPricing) (decimal.Decimal, error) {
	sum := decimal.Zero
	if p.Mode == b.MediaImage {
		if len(u.Images) == 0 || len(u.Images) > dto.MaxImageN || u.Inputs != nil && (*u.Inputs < 0 || *u.Inputs > dto.MaxImageN) {
			return sum, fmt.Errorf("invalid image count")
		}
		if p.Input != nil {
			if u.Inputs == nil {
				return sum, fmt.Errorf("missing input image count")
			}
			sum = decimal.RequireFromString(*p.Input).Mul(decimal.NewFromInt(int64(max(*u.Inputs-p.FreeInputs, 0))))
		}
		if len(p.Rates) == 0 {
			return sum, nil
		}
		for _, tier := range u.Images {
			rate, err := u.rate(p, tier)
			if err != nil {
				return decimal.Zero, err
			}
			sum = sum.Add(decimal.RequireFromString(rate.Price))
		}
		return sum, nil
	}
	r, err := u.rate(p, u.Resolution)
	if err != nil {
		return sum, err
	}
	price := decimal.RequireFromString(r.Price)
	if p.Mode == b.MediaTokens {
		if u.Tokens <= 0 || u.Tokens > math.MaxInt32 {
			return sum, fmt.Errorf("invalid billable video tokens")
		}
		return price.Mul(decimal.NewFromInt(int64(u.Tokens))).Shift(-6), nil
	}
	if !(u.OutputSeconds >= 0 && u.OutputSeconds <= MaxTaskDurationSeconds) || !(u.BilledSeconds >= 0 && u.BilledSeconds <= MaxTaskDurationSeconds) {
		return sum, fmt.Errorf("invalid duration")
	}
	seconds := u.OutputSeconds
	if p.Mode == b.MediaBilled {
		seconds = u.BilledSeconds
	}
	if seconds <= 0 {
		return sum, fmt.Errorf("missing billable duration")
	}
	sum = price.Mul(decimal.NewFromFloat(seconds))
	if p.Mode == b.MediaIO {
		if u.InputSeconds == nil || !(*u.InputSeconds >= 0 && *u.InputSeconds <= MaxTaskDurationSeconds) {
			return decimal.Zero, fmt.Errorf("invalid input duration")
		}
		sum = sum.Add(decimal.RequireFromString(*r.Input).Mul(decimal.NewFromFloat(*u.InputSeconds)))
	}
	if r.HDRExtra != nil {
		if u.HDR == nil || *u.HDR && u.OutputSeconds <= 0 {
			return decimal.Zero, fmt.Errorf("missing HDR evidence")
		}
		if *u.HDR {
			sum = sum.Add(decimal.RequireFromString(*r.HDRExtra).Mul(decimal.NewFromFloat(u.OutputSeconds)))
		}
	}
	return sum, nil
}

// Quota computes an integer target. Only targets, never raw price differences,
// are subtracted by the existing funding session or async ledger.
func (s *MediaBilling) Quota(u MediaUsage) (int, *common.QuotaClamp, error) {
	if err := s.Pricing.Validate(); err != nil {
		return 0, nil, err
	}
	if !(s.QuotaPerUSD > 0 && s.Sale >= 0 && s.Time >= 0) || math.IsInf(s.QuotaPerUSD, 0) || math.IsInf(s.Sale, 0) || math.IsInf(s.Time, 0) {
		return 0, nil, fmt.Errorf("invalid conversion or sale ratio")
	}
	amount, err := u.amount(s.Pricing)
	if err != nil {
		return 0, nil, err
	}
	target := amount.Mul(decimal.NewFromFloat(s.Sale)).Mul(decimal.NewFromFloat(s.Time)).Mul(decimal.NewFromFloat(s.QuotaPerUSD))
	if s.Pricing.Currency == "CNY" {
		if !(s.CNYPerUSD > 0) || math.IsInf(s.CNYPerUSD, 0) {
			return 0, nil, fmt.Errorf("invalid CNY exchange rate")
		}
		target = target.DivRound(decimal.NewFromFloat(s.CNYPerUSD), 0)
	}
	q, clamp := common.QuotaFromDecimalChecked(target)
	if clamp != nil {
		return 0, clamp, clamp
	}
	return q, nil, nil
}
