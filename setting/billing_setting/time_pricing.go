package billing_setting

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/schedule"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const TimePricingOptionKey = "billing_setting.time_pricing"

func ValidateTimePricingJSON(value string) error {
	var rules map[string]schedule.Weekly
	if err := common.UnmarshalJsonStr(value, &rules); err != nil {
		return err
	}
	if rules == nil {
		return fmt.Errorf("expected a model schedule map")
	}
	for model, s := range rules {
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("empty model name")
		}
		if err := s.Validate(true); err != nil {
			return fmt.Errorf("%s: %w", model, err)
		}
	}
	return nil
}

// The configuration loader replaces the whole map under OptionMapRWMutex.
// Published schedules remain immutable, including during in-flight requests.
func TimePricingFor(model string) *schedule.Weekly {
	common.OptionMapRWMutex.RLock()
	s, exact := billingSetting.TimePricing[model]
	if !exact {
		s = billingSetting.TimePricing[ratio_setting.FormatMatchingModelName(model)]
	}
	common.OptionMapRWMutex.RUnlock()
	if !s.Enabled {
		return nil
	}
	return &s
}

// A nil snapshot keeps the legacy pricing path. A configured model also
// locks the default 1x price when the request starts outside a window.
type TimePrice struct {
	Multiplier     float64
	BaseGroupRatio float64
}

func MatchTimePrice(model string, at time.Time) *TimePrice {
	s := TimePricingFor(model)
	if s == nil {
		return nil
	}
	if rule := s.Match(at); rule != nil {
		return &TimePrice{Multiplier: rule.Multiplier}
	}
	return &TimePrice{Multiplier: 1}
}
