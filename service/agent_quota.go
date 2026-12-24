package service

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

type AgentCreditItem struct {
	Type             string  `json:"type"`
	Label            string  `json:"label"`
	CreditsRemaining float64 `json:"creditsRemaining"`
	ExpiresAt        string  `json:"expiresAt"`
}

type AgentQuotaView struct {
	MediaGenerationEntitled bool              `json:"mediaGenerationEntitled"`
	CreditItems             []AgentCreditItem `json:"-"`
	PlanName                string            `json:"planName"`
	SubscriptionStatus      string            `json:"subscriptionStatus"`
	CreditsLimit            float64           `json:"creditsLimit"`
	CreditsUsed             float64           `json:"creditsUsed"`
	CreditsRemaining        float64           `json:"creditsRemaining"`
}

// AgentQuotaAmount converts a settled total (including F1's trace total) once.
// It never formats a currency string or rounds individual transactions.
func AgentQuotaAmount(quota int64) float64 {
	return agentDisplayAmount(decimal.NewFromInt(quota))
}

func agentDisplayAmount(quota decimal.Decimal) float64 {
	// Section 11: keep native points in TOKENS mode pending product confirmation.
	if !operation_setting.IsCurrencyDisplay() {
		return quota.InexactFloat64()
	}
	rate := operation_setting.GetUsdToCurrencyRate(operation_setting.ModelExchangeRate())
	return quota.Mul(decimal.NewFromFloat(rate)).Div(decimal.NewFromFloat(common.QuotaPerUnit)).InexactFloat64()
}

// AgentQuota caps the desktop balance without changing plan details or settlement.
func AgentQuota(user *model.User, token *model.Token) (AgentQuotaView, error) {
	active, err := model.GetAllActiveUserSubscriptions(user.Id)
	if err != nil {
		return AgentQuotaView{}, err
	}
	quota := AgentQuotaView{SubscriptionStatus: "free", CreditItems: []AgentCreditItem{}}
	pref := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
	if len(active) == 0 {
		// A wallet has no billing period. Match the console's account-wide usage.
		quota.CreditsUsed = AgentQuotaAmount(int64(user.UsedQuota))
	}
	includeWallet := pref != "subscription_only"
	remaining := decimal.Zero
	titles := make(map[int]string)
	for i, entry := range active {
		sub := entry.Subscription
		title, ok := titles[sub.PlanId]
		if !ok {
			plan, err := model.GetSubscriptionPlanById(sub.PlanId)
			if err != nil {
				return AgentQuotaView{}, errors.New("subscription plan unavailable")
			}
			title = plan.Title
			titles[sub.PlanId] = title
		}
		if i == 0 {
			quota.SubscriptionStatus = "active"
			quota.PlanName = title
		}
		if pref == "wallet_only" {
			break
		}
		// Match the billing session: every active subscription must permit fallback.
		if pref == "subscription_first" && !sub.AllowWalletOverflow {
			includeWallet = false
		}
		if sub.AmountTotal < 0 || sub.AmountUsed < 0 {
			return AgentQuotaView{}, errors.New("invalid subscription amount")
		}
		if sub.AmountTotal == 0 {
			// An unlimited plan has no finite balance representable in creditItems.
			continue
		}
		// A wallet has no billing period. Do not mix multiple plan periods
		// or substitute the user's lifetime UsedQuota for current-period usage.
		if len(active) == 1 {
			quota.CreditsLimit = AgentQuotaAmount(sub.AmountTotal)
			quota.CreditsUsed = AgentQuotaAmount(sub.AmountUsed)
		}
		left := max(int64(0), sub.AmountTotal-sub.AmountUsed)
		remaining = remaining.Add(decimal.NewFromInt(left))
		quota.CreditItems = append(quota.CreditItems, AgentCreditItem{
			Type: "subscription", Label: title, CreditsRemaining: AgentQuotaAmount(left),
			ExpiresAt: time.Unix(sub.EndTime, 0).UTC().Format(time.RFC3339),
		})
	}
	if includeWallet {
		remaining = remaining.Add(decimal.NewFromInt(int64(user.Quota)))
	}
	if !token.UnlimitedQuota {
		remaining = decimal.Min(remaining, decimal.NewFromInt(int64(token.RemainQuota)))
	}
	quota.CreditsRemaining = agentDisplayAmount(decimal.Max(decimal.Zero, remaining))
	quota.MediaGenerationEntitled = token.Status == common.TokenStatusEnabled && (token.ExpiredTime == -1 || token.ExpiredTime >= common.GetTimestamp()) && quota.CreditsRemaining > 0
	return quota, nil
}
