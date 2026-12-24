package billing_setting

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/schedule"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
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

type TimePriceSnapshot struct {
	Name           string  `json:"name"`
	Timezone       string  `json:"timezone"`
	Start          string  `json:"start"`
	End            string  `json:"end"`
	Multiplier     float64 `json:"multiplier"`
	BaseGroupRatio float64 `json:"base_group_ratio"`
}

// EffectiveRatio applies a frozen time multiplier to the selected group,
// including when replaying a historical charge for a different group.
func (s *TimePriceSnapshot) EffectiveRatio(group float64) float64 {
	if s == nil {
		return group
	}
	return decimal.NewFromFloat(group).Mul(decimal.NewFromFloat(s.Multiplier)).InexactFloat64()
}

func MatchTimePrice(model string, at time.Time) *TimePriceSnapshot {
	s := TimePricingFor(model)
	rule := s.Match(at)
	if rule == nil {
		return nil
	}
	return &TimePriceSnapshot{Name: rule.Name, Timezone: s.Timezone, Start: rule.Start, End: rule.End, Multiplier: rule.Multiplier}
}
