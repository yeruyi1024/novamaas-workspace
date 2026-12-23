package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type AgentUsageTotals struct {
	Quota  int64 `json:"quota"`
	Calls  int64 `json:"calls"`
	Tokens int64 `json:"tokens"`
}

type AgentDay struct {
	AgentUsageTotals
	Date      string `json:"date"`
	Available bool   `json:"available"`
}

type AgentPeriod struct {
	Start     int64                        `json:"start"`
	End       int64                        `json:"end"`
	UpdatedAt int64                        `json:"updated_at"`
	Timezone  string                       `json:"timezone"`
	Currency  BillingCurrency              `json:"currency"`
	Total     AgentUsageTotals             `json:"total"`
	Days      []AgentDay                   `json:"days"`
	Models    map[string]*AgentUsageTotals `json:"models"`
}

func BuildAgentPeriod(ctx context.Context, userID int, period string, now time.Time) (AgentPeriod, error) {
	now = now.In(billingLocation)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, billingLocation)
	switch period {
	case "7d":
		start = start.AddDate(0, 0, -6)
	case "30d":
		start = start.AddDate(0, 0, -29)
	case "month":
		start = start.AddDate(0, 0, 1-now.Day())
	default:
		return AgentPeriod{}, errors.New("invalid Agent usage range")
	}
	currency, err := currentBillingCurrency(false)
	if err != nil {
		return AgentPeriod{}, err
	}
	result := AgentPeriod{Start: start.Unix(), End: now.Unix(), UpdatedAt: now.Unix(), Timezone: billingLocation.String(), Currency: currency, Models: map[string]*AgentUsageTotals{}}
	for date := start; !date.After(now); date = date.AddDate(0, 0, 1) {
		result.Days = append(result.Days, AgentDay{Date: date.Format(time.DateOnly), Available: common.LogConsumeEnabled})
	}
	filter := model.CostAccountingFilter{UserID: userID, StartTimestamp: result.Start, EndTimestamp: result.End}
	err = model.WalkAgentCharges(ctx, filter, func(log *model.Log, call bool) error {
		day := &result.Days[(log.CreatedAt-result.Start)/86400]
		if result.Models[log.ModelName] == nil {
			result.Models[log.ModelName] = &AgentUsageTotals{}
		}
		delta := int64(log.Quota)
		if log.Type == model.LogTypeRefund {
			delta = -delta
		}
		for _, target := range []*AgentUsageTotals{&result.Total, &day.AgentUsageTotals, result.Models[log.ModelName]} {
			if delta > int64(common.MaxWalletQuota)-target.Quota || delta < -int64(common.MaxWalletQuota)-target.Quota {
				return model.ErrBillingEvidenceIntegrity
			}
			target.Quota += delta
			if call {
				target.Calls++
				target.Tokens += int64(log.PromptTokens) + int64(log.CompletionTokens)
			}
		}
		return nil
	})
	return result, err
}
