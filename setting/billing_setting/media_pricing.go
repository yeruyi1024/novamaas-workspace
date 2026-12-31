package billing_setting

import (
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	MediaPricingOptionKey = "billing_setting.media_pricing"
	MediaImage            = "image"
	MediaOutput           = "output_seconds"
	MediaIO               = "io_seconds"
	MediaBilled           = "billed_seconds"
	MediaTokens           = "video_tokens"
)

// Prices stay in their original currency and decimal spelling across the console,
// option storage, public catalog and task snapshots. Nil conditions are wildcards.
type MediaPricing struct {
	Mode       string      `json:"mode"`
	Currency   string      `json:"currency"`
	Input      *string     `json:"input,omitempty"`
	FreeInputs int         `json:"free_inputs,omitempty"`
	Rates      []MediaRate `json:"rates,omitempty"`
}

type MediaRate struct {
	Resolution string  `json:"resolution,omitempty"`
	Layer      bool    `json:"layer,omitempty"`
	Reference  *bool   `json:"reference,omitempty"`
	Audio      *bool   `json:"audio,omitempty"`
	HDR        *bool   `json:"hdr,omitempty"`
	Price      string  `json:"price"`
	Input      *string `json:"input,omitempty"`
	HDRExtra   *string `json:"hdr_extra,omitempty"`
}

// Keep the catalog read path independent of the option writer's lock order.
var mediaPrices atomic.Pointer[map[string]MediaPricing]

func PublishMediaPricing(prices map[string]MediaPricing) { mediaPrices.Store(&prices) }

func MediaPricingFor(model string) *MediaPricing {
	if prices := mediaPrices.Load(); prices != nil {
		if p, ok := (*prices)[model]; ok {
			return &p
		}
	}
	return nil
}

var mediaPricePattern = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,18})?$`)

func ParseMediaPricing(raw string) (map[string]MediaPricing, error) {
	var prices map[string]MediaPricing
	if err := common.UnmarshalStrict([]byte(raw), &prices); err != nil {
		return nil, fmt.Errorf("media_pricing: %w", err)
	}
	if prices == nil {
		return nil, fmt.Errorf("media_pricing: expected a model map")
	}
	for model, p := range prices {
		if model == "" || model != strings.TrimSpace(model) || model == common.HyImageModel {
			return nil, fmt.Errorf("invalid media_pricing model %q", model)
		}
		if err := p.Validate(); err != nil {
			return nil, fmt.Errorf("media_pricing[%s]: %w", model, err)
		}
	}
	return prices, nil
}

func (p MediaPricing) Validate() error {
	switch p.Mode {
	case MediaImage, MediaIO, MediaOutput, MediaTokens, MediaBilled:
	default:
		return fmt.Errorf("invalid mode")
	}
	if p.Currency != "CNY" && p.Currency != "USD" {
		return fmt.Errorf("invalid currency")
	}
	if p.Input != nil && (p.Mode != MediaImage || !mediaPricePattern.MatchString(*p.Input)) {
		return fmt.Errorf("invalid input price")
	}
	if p.FreeInputs < 0 || p.FreeInputs > dto.MaxImageN || (p.FreeInputs != 0 && p.Input == nil) {
		return fmt.Errorf("invalid free_inputs")
	}
	if len(p.Rates) == 0 && p.Input == nil {
		return fmt.Errorf("missing rates")
	}
	for i, r := range p.Rates {
		if !mediaPricePattern.MatchString(r.Price) {
			return fmt.Errorf("rates[%d].price must be a non-negative decimal", i)
		}
		if (p.Mode == MediaIO) != (r.Input != nil) || r.Input != nil && !mediaPricePattern.MatchString(*r.Input) {
			return fmt.Errorf("invalid rates[%d].input", i)
		}
		if p.Mode != MediaImage && r.Layer || p.Mode == MediaImage && r.Reference != nil {
			return fmt.Errorf("invalid rates[%d] layer/reference", i)
		}
		if (p.Mode == MediaImage || p.Mode == MediaTokens) && (r.Audio != nil || r.HDR != nil || r.HDRExtra != nil) {
			return fmt.Errorf("invalid rates[%d] audio/HDR", i)
		}
		if r.HDRExtra != nil && (r.HDR != nil || !mediaPricePattern.MatchString(*r.HDRExtra)) {
			return fmt.Errorf("invalid rates[%d].hdr_extra", i)
		}
		switch r.Resolution {
		case "":
		case "1K", "1.5K", "2K", "3K", "4K":
		case "480P", "720P", "1080P":
			if p.Mode == MediaImage {
				return fmt.Errorf("invalid rates[%d].resolution", i)
			}
		default:
			return fmt.Errorf("invalid rates[%d].resolution", i)
		}
		for j, prev := range p.Rates[:i] {
			if prev.Layer != r.Layer || prev.Resolution != "" && r.Resolution != "" && prev.Resolution != r.Resolution {
				continue
			}
			if overlaps(r.Reference, prev.Reference) && overlaps(r.HDR, prev.HDR) && overlaps(r.Audio, prev.Audio) {
				return fmt.Errorf("rates[%d] overlaps rates[%d]", i, j)
			}
		}
	}
	return nil
}

func overlaps(a, b *bool) bool { return a == nil || b == nil || *a == *b }
