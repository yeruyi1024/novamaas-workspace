package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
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
		{"USD", 0.000002}, {"CNY", 0.000014}, {"CUSTOM", 0.000007}, {"TOKENS", 0.000002},
	} {
		settings.QuotaDisplayType = tc.mode
		assert.InDelta(t, tc.want, AgentQuotaAmount(1), 1e-15, tc.mode)
	}
}
