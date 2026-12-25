package service

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// Reserve after the final channel selection. No retry may select a new group
// or reprice this order once the generation POST is dispatched.
func ReserveHyImage(c *gin.Context, info *relaycommon.RelayInfo) (*model.HyImageOrder, *types.NewAPIError) {
	unavailable := types.NewErrorWithStatusCode(errors.New("image accounting unavailable"), types.ErrorCodeUpdateDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	if !common.LogConsumeEnabled || info.RequestId == "" || info.TokenId <= 0 || info.IsPlayground {
		return nil, unavailable
	}
	if _, err := model.NormalizeCostDiscount(info.CostDiscount); err != nil {
		return nil, unavailable
	}
	quote, err := common.Marshal(gin.H{
		"cny": info.CNYQuote, "ratio": info.PriceData.ModelRatio,
		"group": info.UsingGroup, "group_ratio": info.PriceData.GroupRatioInfo,
		"time": info.TimePrice, "cost_discount": info.CostDiscount,
	})
	if err != nil {
		return nil, unavailable
	}
	order := &model.HyImageOrder{
		RequestID: info.RequestId, UserID: info.UserId, TokenID: info.TokenId,
		ChannelID: info.ChannelId, Stage: "reserving", Delivery: "pending",
		Reserved: info.PriceData.QuotaToPreConsume, Funding: "free", Quote: string(quote),
	}
	if err = model.DB.Create(order).Error; err != nil {
		return nil, unavailable
	}
	if !info.PriceData.FreeModel {
		if apiErr := PreConsumeBilling(c, order.Reserved, info); apiErr != nil {
			stage := "reserve_failed"
			if apiErr.GetErrorCode() == types.ErrorCodeUpdateDataError {
				stage = "reserve_unknown"
			}
			if err = order.Advance(stage); err != nil {
				logger.LogError(c, "image reservation status unavailable")
			}
			return nil, apiErr
		}
		order.Funding = info.BillingSource
		order.SubscriptionID = info.SubscriptionId
		session := info.Billing.(*BillingSession)
		session.hyImage = order
		if wallet, ok := session.funding.(*WalletFunding); ok {
			order.OperationID = wallet.operation.ID
		}
	}
	if err = order.Advance("dispatched"); err != nil {
		if info.Billing != nil {
			info.Billing.Refund(c)
		}
		return nil, unavailable
	}
	return order, nil
}

func SettleHyImage(c *gin.Context, info *relaycommon.RelayInfo, order *model.HyImageOrder, usage dto.Usage) error {
	quota, err := info.HyImageQuota(info.HyImageTokens)
	if err != nil || quota > order.Reserved {
		return errors.New("invalid image settlement")
	}
	order.Actual = quota
	// Persist the proposed log before committing the charge. Its subscription
	// delta must describe the final balance even if recovery runs after restart.
	if info.BillingSource == BillingSourceSubscription {
		info.SubscriptionPostDelta = int64(quota - order.Reserved)
	}
	p := info.PriceData
	other := GenerateTextOtherInfo(c, info, p.ModelRatio, p.GroupRatioInfo.GroupRatio, 1, 0, 0, p.ModelPrice, p.GroupRatioInfo.GroupSpecialRatio)
	other["billing_source_field"] = "tokenhub_usage.total_tokens"
	other["billing_tokens"] = info.HyImageTokens
	other["usage_total_tokens"] = usage.TotalTokens
	other["pre_consumed_quota"] = order.Reserved
	other["settled_quota"] = quota
	if info.CNYQuote != nil {
		other["cny_quote"] = info.CNYQuote
	}
	if info.TimePrice != nil {
		other["time_price"] = info.TimePrice
	}
	var cost *model.CostAccountingInput
	if quota == 0 && p.GroupRatioInfo.GroupRatio == 0 {
		cost = buildSaleCostAccountingInput(model.LogTypeConsume, 0, 1, "")
	} else {
		cost = buildCostAccountingInput(info, quota)
	}
	if cost == nil {
		return errors.Join(errors.New("missing image cost basis"), order.Advance("cost_basis_failed"))
	}
	attachQuotaSaturation(c, info, other)
	switch order.Tokens {
	case 15000, 20000, 22500, 30000:
	default:
		logger.LogWarn(c, fmt.Sprintf("review new Tencent image usage tier: %d", order.Tokens))
	}
	log := model.BuildConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId, ModelName: info.OriginModelName, Group: info.UsingGroup,
		PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		TokenName: c.GetString("token_name"), TokenId: info.TokenId,
		Quota: quota, Content: "生成数量 1", UseTimeSeconds: int(time.Since(info.StartTime).Seconds()), Other: other,
	})
	data, err := common.Marshal(model.HyImageEvidence{Log: *log, Cost: *cost})
	if err != nil {
		return err
	}
	order.Evidence = string(data)
	if err = order.Advance("settling"); err != nil {
		return err
	}
	if err = SettleBilling(c, info, quota); err != nil {
		return errors.Join(err, order.Advance("settlement_failed"))
	}
	if info.PriceData.FreeModel {
		model.UpdateUserUsedQuotaAndRequestCount(info.UserId, 0)
		if err = order.Advance("settled"); err != nil {
			return err
		}
	}
	return order.WriteEvidence(0)
}
