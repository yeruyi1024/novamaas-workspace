package service

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

type AgentCreditItem struct {
	Type             string  `json:"type"`
	Label            string  `json:"label"`
	CreditsRemaining float64 `json:"creditsRemaining"`
	ExpiresAt        string  `json:"expiresAt"`
}

type AgentQuotaView struct {
	CreditItems        []AgentCreditItem `json:"-"`
	PlanName           string            `json:"planName"`
	SubscriptionStatus string            `json:"subscriptionStatus"`
	CreditsLimit       float64           `json:"creditsLimit"`
	CreditsUsed        float64           `json:"creditsUsed"`
	CreditsRemaining   float64           `json:"creditsRemaining"`
}

// AgentQuota supplies the mandatory exchange fields. Zero limit denotes an
// uncapped wallet. Keep lifetime wallet usage separate from plan periods.
func AgentQuota(user *model.User) (AgentQuotaView, error) {
	rate := 1.0
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		rate = operation_setting.USDExchangeRate
	case operation_setting.QuotaDisplayTypeCustom:
		if custom := operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate; custom > 0 {
			rate = custom
		}
	}
	amount := func(units int64) float64 { return float64(units) / common.QuotaPerUnit * rate }
	result := AgentQuotaView{CreditItems: []AgentCreditItem{}, PlanName: "NovaMaaS", SubscriptionStatus: "free"}
	pref := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
	subs, err := model.GetAllActiveUserSubscriptions(user.Id)
	if err != nil {
		return result, err
	}
	if pref != "subscription_only" {
		result.CreditsRemaining = amount(int64(user.Quota))
	}
	if len(subs) == 0 {
		if pref != "subscription_only" {
			result.CreditsUsed = amount(int64(user.UsedQuota))
		}
		return result, nil
	}
	result.SubscriptionStatus = "active"
	if pref == "wallet_only" {
		result.CreditsUsed = amount(int64(user.UsedQuota))
	}
	plans := make(map[int]string)
	for i, summary := range subs {
		sub := summary.Subscription
		title, ok := plans[sub.PlanId]
		if !ok {
			plan, err := model.GetSubscriptionPlanById(sub.PlanId)
			if err != nil {
				return result, errors.New("subscription plan unavailable")
			}
			title = plan.Title
			plans[sub.PlanId] = title
		}
		if i == 0 {
			result.PlanName = title
		}
		if pref == "wallet_only" {
			break
		}
		remaining := amount(max(0, sub.AmountTotal-sub.AmountUsed))
		result.CreditItems = append(result.CreditItems, AgentCreditItem{Type: "subscription", Label: title, CreditsRemaining: remaining, ExpiresAt: time.Unix(sub.EndTime, 0).UTC().Format(time.RFC3339)})
		result.CreditsLimit += amount(sub.AmountTotal)
		result.CreditsUsed += amount(sub.AmountUsed)
		result.CreditsRemaining += remaining
	}
	return result, nil
}
