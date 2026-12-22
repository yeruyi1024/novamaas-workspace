package service

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// Only desktop fields belong here. In particular, never embed the dashboard user.
type AgentUser struct {
	YID         string  `json:"yid"`
	Nickname    string  `json:"nickname"`
	AvatarURL   *string `json:"avatarUrl"`
	AccountMode string  `json:"accountMode"`
}

type AgentProfile struct {
	AgentUser
	ID     int `json:"id"`
	Status int `json:"status"`
}

type AgentQuota struct {
	PlanName           string  `json:"planName"`
	SubscriptionStatus string  `json:"subscriptionStatus"`
	CreditsLimit       float64 `json:"creditsLimit"`
	CreditsUsed        float64 `json:"creditsUsed"`
	CreditsRemaining   float64 `json:"creditsRemaining"`
}

type AgentCreditItem struct {
	Type             string  `json:"type"`
	Label            string  `json:"label"`
	CreditsRemaining float64 `json:"creditsRemaining"`
	ExpiresAt        string  `json:"expiresAt"`
}

type AgentSummary struct {
	ID                    int               `json:"id"`
	Nickname              string            `json:"nickname"`
	AvatarURL             *string           `json:"avatarUrl"`
	TotalCreditsRemaining float64           `json:"totalCreditsRemaining"`
	CreditItems           []AgentCreditItem `json:"creditItems"`
}

// B1 can embed this snapshot alongside its tokens. C3 uses Summary internally.
type AgentAccountSnapshot struct {
	User    AgentUser    `json:"user"`
	Quota   AgentQuota   `json:"quota"`
	Summary AgentSummary `json:"-"`
}

func agentUser(user *model.User) AgentUser {
	name := strings.TrimSpace(user.DisplayName)
	if name == "" {
		name = user.Username
	}
	return AgentUser{YID: strconv.Itoa(user.Id), Nickname: name, AccountMode: "personal"}
}

func GetAgentProfile(userID int) (AgentProfile, error) {
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return AgentProfile{}, err
	}
	return AgentProfile{AgentUser: agentUser(user), ID: user.Id, Status: user.Status}, nil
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
	rate := operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
	return quota.Mul(decimal.NewFromFloat(rate)).Div(decimal.NewFromFloat(common.QuotaPerUnit)).InexactFloat64()
}

func GetAgentAccountSnapshot(userID int) (AgentAccountSnapshot, error) {
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return AgentAccountSnapshot{}, err
	}
	active, err := model.GetAllActiveUserSubscriptions(userID)
	if err != nil {
		return AgentAccountSnapshot{}, err
	}
	titles := make(map[int]string)
	for _, entry := range active {
		id := entry.Subscription.PlanId
		if _, exists := titles[id]; exists {
			continue
		}
		plan, err := model.GetSubscriptionPlanById(id)
		if err != nil {
			return AgentAccountSnapshot{}, err
		}
		titles[id] = plan.Title
	}
	return buildAgentAccountSnapshot(user, active, titles)
}

func buildAgentAccountSnapshot(user *model.User, active []model.SubscriptionSummary, titles map[int]string) (AgentAccountSnapshot, error) {
	account := agentUser(user)
	summary := AgentSummary{ID: user.Id, Nickname: account.Nickname, AvatarURL: account.AvatarURL, CreditItems: []AgentCreditItem{}}
	quota := AgentQuota{SubscriptionStatus: "free"}
	// Section 11 provisional display policy. A wallet has no billing period.
	// Count only funding sources allowed by the existing billing preference.
	pref := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
	includeWallet := pref != "subscription_only"
	remaining := decimal.Zero
	for _, entry := range active {
		sub := entry.Subscription
		if sub.AmountUsed < 0 || sub.AmountTotal < 0 {
			return AgentAccountSnapshot{}, errors.New("invalid subscription amount")
		}
		if quota.SubscriptionStatus == "free" {
			quota.SubscriptionStatus = "active"
			quota.PlanName = titles[sub.PlanId]
		}
		if pref == "subscription_first" && !sub.AllowWalletOverflow {
			includeWallet = false
		}
		if pref == "wallet_only" || sub.AmountTotal == 0 {
			continue
		}
		if len(active) == 1 {
			quota.CreditsLimit = AgentQuotaAmount(sub.AmountTotal)
			quota.CreditsUsed = AgentQuotaAmount(sub.AmountUsed)
		}
		left := max(int64(0), sub.AmountTotal-sub.AmountUsed)
		remaining = remaining.Add(decimal.NewFromInt(left))
		summary.CreditItems = append(summary.CreditItems, AgentCreditItem{
			Type: "subscription", Label: titles[sub.PlanId], CreditsRemaining: AgentQuotaAmount(left),
			ExpiresAt: time.Unix(sub.EndTime, 0).UTC().Format(time.RFC3339),
		})
	}
	if includeWallet {
		remaining = remaining.Add(decimal.NewFromInt(int64(user.Quota)))
	}
	quota.CreditsRemaining = agentDisplayAmount(remaining)
	summary.TotalCreditsRemaining = quota.CreditsRemaining
	return AgentAccountSnapshot{User: account, Quota: quota, Summary: summary}, nil
}
