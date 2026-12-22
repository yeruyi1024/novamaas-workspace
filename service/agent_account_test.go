package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentQuotaAmount(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	original, rate, unit := *settings, operation_setting.USDExchangeRate, common.QuotaPerUnit
	t.Cleanup(func() { *settings, operation_setting.USDExchangeRate, common.QuotaPerUnit = original, rate, unit })
	common.QuotaPerUnit, operation_setting.USDExchangeRate, settings.CustomCurrencyExchangeRate = 500000, 7, 3.5
	for _, tc := range []struct {
		mode string
		want float64
	}{
		{"USD", 0.000002}, {"CNY", 0.000014}, {"CUSTOM", 0.000007}, {"TOKENS", 1},
	} {
		settings.QuotaDisplayType = tc.mode
		assert.Equal(t, tc.want, AgentQuotaAmount(1), tc.mode)
	}
}

func TestAgentAccountFunding(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	mode, unit := settings.QuotaDisplayType, common.QuotaPerUnit
	t.Cleanup(func() { settings.QuotaDisplayType, common.QuotaPerUnit = mode, unit })
	settings.QuotaDisplayType, common.QuotaPerUnit = "USD", 100
	user := &model.User{Id: 42, Username: "fallback", Quota: 5000, UsedQuota: 99000}
	wallet, err := buildAgentAccountSnapshot(user, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "fallback", wallet.User.Nickname)
	assert.Equal(t, "free", wallet.Quota.SubscriptionStatus)
	assert.Equal(t, 50.0, wallet.Summary.TotalCreditsRemaining)
	assert.Zero(t, wallet.Quota.CreditsUsed)
	assert.Zero(t, wallet.Quota.CreditsLimit)
	assert.Equal(t, []AgentCreditItem{}, wallet.Summary.CreditItems)
	user.Quota -= 5
	after, err := buildAgentAccountSnapshot(user, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 49.95, after.Quota.CreditsRemaining)
	assert.Equal(t, after.Quota.CreditsRemaining, after.Summary.TotalCreditsRemaining)
	assert.Equal(t, 0.05, AgentQuotaAmount(2+3))
	user.Quota += 5
	sub := &model.UserSubscription{PlanId: 1, AmountTotal: 10000, AmountUsed: 3000, EndTime: 1800000000}
	for _, tc := range []struct {
		pref     string
		overflow bool
		want     float64
	}{
		{"subscription_only", true, 70}, {"wallet_only", false, 50}, {"subscription_first", false, 70}, {"subscription_first", true, 120}, {"wallet_first", false, 120},
	} {
		user.SetSetting(dto.UserSetting{BillingPreference: tc.pref})
		sub.AllowWalletOverflow = tc.overflow
		got, err := buildAgentAccountSnapshot(user, []model.SubscriptionSummary{{Subscription: sub}}, map[int]string{1: "Pro"})
		require.NoError(t, err)
		assert.Equal(t, "active", got.Quota.SubscriptionStatus)
		assert.Equal(t, "Pro", got.Quota.PlanName)
		assert.Equal(t, tc.want, got.Quota.CreditsRemaining, tc.pref)
		assert.Equal(t, tc.want, got.Summary.TotalCreditsRemaining)
		if tc.pref == "wallet_only" {
			assert.Empty(t, got.Summary.CreditItems)
			continue
		}
		assert.Equal(t, 100.0, got.Quota.CreditsLimit)
		assert.Equal(t, 30.0, got.Quota.CreditsUsed)
		require.Len(t, got.Summary.CreditItems, 1)
		assert.Equal(t, "subscription", got.Summary.CreditItems[0].Type)
		assert.Equal(t, 70.0, got.Summary.CreditItems[0].CreditsRemaining)
	}
}
