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
	s := info.MediaBilling
	if s == nil || s.Status != "queued" {
		s = MediaQuote(pricing, info.TimePrice)
	}
	s.Reserved = usage
	s.Sale = *ratio.SaleBaseRatio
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

// MediaQuote freezes the model terms at admission. The dispatch channel is
// selected later for queued images, so the sale ratio is applied separately.
func MediaQuote(pricing billing_setting.MediaPricing, at *billing_setting.TimePrice) *relaycommon.MediaBilling {
	s := &relaycommon.MediaBilling{Pricing: pricing, QuotaPerUSD: common.QuotaPerUnit, Time: 1}
	if at != nil {
		s.Time = at.Multiplier
	}
	if pricing.Currency == "CNY" {
		s.CNYPerUSD = operation_setting.ModelExchangeRate()
	}
	return s
}
