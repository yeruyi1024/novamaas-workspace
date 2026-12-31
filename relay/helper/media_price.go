package helper

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

// Freeze the base sale ratio and time multiplier separately. GroupRatio is
// already time-adjusted and remains on PriceData for legacy cost accounting.
func PrepareMediaPrice(info *relaycommon.RelayInfo, pricing billing_setting.MediaPricing, ratio types.GroupRatioInfo, usage relaycommon.MediaUsage) error {
	if ratio.SaleBaseRatio == nil {
		return fmt.Errorf("missing media sale ratio")
	}
	s := &relaycommon.MediaBilling{Pricing: pricing, Reserved: usage, Sale: *ratio.SaleBaseRatio, Time: 1, QuotaPerUSD: common.QuotaPerUnit}
	if info.TimePrice != nil {
		s.Time = info.TimePrice.Multiplier
	}
	if pricing.Currency == "CNY" {
		s.CNYPerUSD = operation_setting.ModelExchangeRate()
	}
	quota, clamp, err := s.Quota(usage)
	info.QuotaClamp = clamp
	if err != nil {
		return err
	}
	info.MediaBilling = s
	info.ForcePreConsume = true
	info.PriceData = types.PriceData{GroupRatioInfo: ratio, Quota: quota, QuotaToPreConsume: quota, FreeModel: quota == 0}
	return nil
}
