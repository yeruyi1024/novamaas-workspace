package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo) {
	tokenName := c.GetString("token_name")
	logContent := ""
	if info.TaskRelayInfo != nil {
		logContent = fmt.Sprintf("操作 %s", info.Action)
	}
	// 支持任务仅按次计费
	if vb := info.VideoPerSecondBilling; vb != nil && vb.Estimate != nil {
		if vb.Estimate.HasInputVideo {
			logContent = fmt.Sprintf("%s，按秒预扣（分辨率 %s，输出 %.3fs×%s%g/s，输入视频 %.3fs×%s%g/s）",
				logContent,
				vb.Estimate.SentResolution,
				vb.Estimate.PreConsumeOutputSeconds,
				vb.PreConsumeRate.Symbol(), vb.PreConsumeRate.OutputPricePerSecond,
				vb.Estimate.PreConsumeInputSeconds,
				vb.PreConsumeRate.Symbol(), vb.PreConsumeRate.InputVideoPricePerSecond,
			)
		} else {
			logContent = fmt.Sprintf("%s，按秒预扣（分辨率 %s，输出 %.3fs×%s%g/s）",
				logContent,
				vb.Estimate.SentResolution,
				vb.Estimate.PreConsumeOutputSeconds,
				vb.PreConsumeRate.Symbol(), vb.PreConsumeRate.OutputPricePerSecond,
			)
		}
	} else if common.StringsContains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = fmt.Sprintf("%s，按次计费", logContent)
	} else {
		if otherRatios := info.PriceData.OtherRatios(); len(otherRatios) > 0 {
			var contents []string
			for key, ra := range otherRatios {
				if 1.0 != ra {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ra))
				}
			}
			if len(contents) > 0 {
				logContent = fmt.Sprintf("%s, 计算参数：%s", logContent, strings.Join(contents, ", "))
			}
		}
	}
	other := make(map[string]interface{})
	other["is_task"] = true
	if s := info.MediaBilling; s != nil {
		other["billing_mode"] = "media"
		other["media_billing"] = s
		other["is_task"] = info.TaskRelayInfo != nil
		logContent = "media " + s.Pricing.Mode + " " + s.Status
	}
	if vb := info.VideoPerSecondBilling; vb != nil && vb.Estimate != nil {
		other["billing_mode"] = billing_setting.BillingModeVideoPerSecond
		other["video_billing"] = map[string]interface{}{
			"currency":                     vb.PreConsumeRate.Currency,
			"cny_per_usd":                  vb.PreConsumeRate.CNYPerUSD,
			"sent_resolution":              vb.Estimate.SentResolution,
			"requested_output_seconds":     vb.Estimate.RequestedOutputSeconds,
			"output_auto_duration":         vb.Estimate.OutputAutoDuration,
			"pre_consume_output_seconds":   vb.Estimate.PreConsumeOutputSeconds,
			"output_price_per_second":      vb.PreConsumeRate.OutputPricePerSecond,
			"has_input_video":              vb.Estimate.HasInputVideo,
			"input_video_count":            vb.Estimate.InputVideoCount,
			"probed_input_video_seconds":   vb.Estimate.ProbedInputVideoSeconds,
			"pre_consume_input_seconds":    vb.Estimate.PreConsumeInputSeconds,
			"input_video_price_per_second": vb.PreConsumeRate.InputVideoPricePerSecond,
			"input_duration_source":        vb.Estimate.InputDurationSource,
		}
	}
	otherRatios := info.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = make(map[string]float64)
	}
	other["other_ratios"] = otherRatios
	if info.TaskRelayInfo != nil && info.PublicTaskID != "" {
		other["task_id"] = info.PublicTaskID
		if common.GetContextKeyBool(c, constant.ContextKeyVideoTaskRequestBodyStored) {
			other["request_body_available"] = true
		}
	}
	if common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted) {
		other["temporary_media_converted"] = true
		if count := common.GetContextKeyInt(c, constant.ContextKeyTemporaryMediaConvertedCount); count > 0 {
			other["temporary_media_converted_count"] = count
		}
	}
	if info.TaskRelayInfo != nil && info.RequestMetrics.HasData() {
		other["request_metrics"] = info.RequestMetrics
	}
	other["request_path"] = c.Request.URL.Path
	other["model_price"] = info.PriceData.ModelPrice
	if info.PriceData.ModelRatio > 0 {
		other["model_ratio"] = info.PriceData.ModelRatio
	}
	other["group_ratio"] = info.PriceData.GroupRatioInfo.GroupRatio
	appendSaleInfo(other, info.PriceData.GroupRatioInfo.SaleSnapshot, info.FinalPreConsumedQuota)
	if info.TimePrice != nil {
		other["time_multiplier"] = info.TimePrice.Multiplier
	}
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other["user_group_ratio"] = info.PriceData.GroupRatioInfo.GroupSpecialRatio
	}
	if info.IsModelMapped {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = info.UpstreamModelName
	}
	attachQuotaSaturation(c, info, other)
	costAccounting := buildCostAccountingInput(info, info.PriceData.Quota)
	if costAccounting != nil && (info.MediaBilling == nil || info.TaskRelayInfo != nil) {
		costAccounting.EventKey = taskCostAccountingEventKey(info.PublicTaskID)
	}
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId:      info.ChannelId,
		ModelName:      info.OriginModelName,
		TokenName:      tokenName,
		Quota:          info.PriceData.Quota,
		Content:        logContent,
		TokenId:        info.TokenId,
		Group:          info.UsingGroup,
		Other:          other,
		CostAccounting: costAccounting,
	})
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, info.PriceData.Quota)
	model.UpdateChannelUsedQuota(info.ChannelId, info.PriceData.Quota)
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// resolveTokenKey 通过 TokenId 运行时获取令牌 Key（用于 Redis 缓存操作）。
// 如果令牌已被删除或查询失败，返回空字符串。
func resolveTokenKey(ctx context.Context, tokenId int, taskID string) string {
	token, err := model.GetTokenById(tokenId)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("获取令牌 key 失败 (tokenId=%d, task=%s): %s", tokenId, taskID, err.Error()))
		return ""
	}
	return token.Key
}

// taskIsSubscription 判断任务是否通过订阅计费。
func taskIsSubscription(task *model.Task) bool {
	return task.PrivateData.BillingSource == BillingSourceSubscription && task.PrivateData.SubscriptionId > 0
}

// Persisted tasks commit the funding adjustment and the new target
// together. Older in-memory subscription tasks have no row to lock.
func taskAdjustFunding(task *model.Task, target int) (bool, error) {
	if task.ID == 0 && taskIsSubscription(task) {
		err := model.PostConsumeUserSubscriptionDelta(task.PrivateData.SubscriptionId, int64(target-task.Quota))
		return err == nil, err
	}
	return model.AdjustBillingTaskQuota(task, target, taskModelName(task))
}

// taskAdjustTokenQuota 调整任务的令牌额度，delta > 0 表示扣费，delta < 0 表示退还。
// 需要通过 resolveTokenKey 运行时获取 key（不从 PrivateData 中读取）。
func taskAdjustTokenQuota(ctx context.Context, task *model.Task, delta int) {
	if task.PrivateData.TokenId <= 0 || delta == 0 {
		return
	}
	tokenKey := resolveTokenKey(ctx, task.PrivateData.TokenId, task.TaskID)
	if tokenKey == "" {
		return
	}
	var err error
	if delta > 0 {
		err = model.DecreaseTokenQuota(task.PrivateData.TokenId, tokenKey, delta)
	} else {
		err = model.IncreaseTokenQuota(task.PrivateData.TokenId, tokenKey, -delta)
	}
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("调整令牌额度失败 (delta=%d, task=%s): %s", delta, task.TaskID, err.Error()))
	}
}

// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task) map[string]interface{} {
	other := make(map[string]interface{})
	otherRatios := make(map[string]float64)
	if bc := task.PrivateData.BillingContext; bc != nil {
		other["model_price"] = bc.ModelPrice
		if bc.ModelRatio > 0 {
			other["model_ratio"] = bc.ModelRatio
		}
		other["group_ratio"] = bc.GroupRatio
		appendSaleInfo(other, bc.SaleSnapshot, -1)
		if admin, ok := other["admin_info"].(map[string]any); ok && task.Properties.RequestID != "" {
			admin["submission_request_id"] = task.Properties.RequestID
		}
		if bc.TimeMultiplier > 0 {
			other["time_multiplier"] = bc.TimeMultiplier
		}
		if bc.SaleRatioSource == "customer" && bc.SaleBaseRatio != nil {
			other["user_group_ratio"] = *bc.SaleBaseRatio
		}
		if bc.MediaBilling != nil {
			other["billing_mode"] = "media"
			other["media_billing"] = bc.MediaBilling
		}
		if bc.VideoBilling != nil {
			other["billing_mode"] = billing_setting.BillingModeVideoPerSecond
			other["video_billing"] = bc.VideoBilling
		}
		if priceData := taskBillingContextPriceData(bc); priceData != nil {
			otherRatios = priceData.OtherRatios()
			for k, v := range otherRatios {
				other[k] = v
			}
		}
	}
	other["is_task"] = true
	other["other_ratios"] = otherRatios
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = props.UpstreamModelName
	}
	return other
}

func taskBillingContextPriceData(bc *model.TaskBillingContext) *types.PriceData {
	if bc == nil || len(bc.OtherRatios) == 0 {
		return nil
	}
	priceData := &types.PriceData{}
	if !priceData.ReplaceOtherRatios(bc.OtherRatios) {
		return nil
	}
	return priceData
}

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

// RefundTaskQuota 统一的任务失败退款逻辑。
// 当异步任务失败时，退还资金与令牌额度，并回减用户和渠道用量。
// 返回资金来源是否已成功退还；失败时保留 quota，供显式重试或人工对账。
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) bool {
	quota := task.Quota
	if quota == 0 {
		return true
	}

	// 1. 退还资金来源（钱包或订阅）
	applied, err := taskAdjustFunding(task, 0)
	if err != nil {
		logger.LogWarn(ctx, "task refund failed: "+err.Error())
		return false
	}
	if !applied {
		task.Quota = 0
		return true
	}

	// 2. 退还令牌额度
	taskAdjustTokenQuota(ctx, task, -quota)

	// 3. 回减预扣时累计的用户和渠道用量，请求次数保持不变
	model.UpdateUserUsedQuota(task.UserId, -quota)
	model.UpdateChannelUsedQuota(task.ChannelId, -quota)

	// 4. 记录日志
	other := taskBillingOther(task)
	other["task_id"] = task.TaskID
	other["reason"] = reason
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:         task.UserId,
		LogType:        model.LogTypeRefund,
		Content:        "",
		ChannelId:      task.ChannelId,
		ModelName:      taskModelName(task),
		Quota:          quota,
		TokenId:        task.PrivateData.TokenId,
		Group:          task.Group,
		Other:          other,
		CostAccounting: buildTaskCostAccountingInput(task, model.LogTypeRefund, quota),
	})

	task.Quota = 0
	return true
}

// RecalculateTaskQuota 通用的异步差额结算。
// actualQuota 是任务完成后的实际应扣额度，与预扣额度 (task.Quota) 做差额结算。
// reason 用于日志记录（例如 "token重算" 或 "adaptor调整"）。
// clamps 可选：若计算 actualQuota 时发生额度饱和，将其记入日志 admin_info（仅管理员可见）。
func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason string, clamps ...*common.QuotaClamp) {
	if actualQuota <= 0 {
		return
	}
	_ = recalculateTaskQuota(ctx, task, actualQuota, reason, clamps...)
}

func recalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason string, clamps ...*common.QuotaClamp) error {
	if actualQuota < 0 {
		return fmt.Errorf("negative actual quota: %d", actualQuota)
	}
	preConsumedQuota := task.Quota
	quotaDelta := actualQuota - preConsumedQuota

	if quotaDelta == 0 {
		logger.LogInfo(ctx, fmt.Sprintf("任务 %s 预扣费准确（%s，%s）",
			task.TaskID, logger.LogQuota(actualQuota), reason))
		for _, clamp := range clamps {
			if clamp != nil {
				logger.LogWarn(ctx, fmt.Sprintf("任务 %s 结算额度触发饱和上限: %+v", task.TaskID, *clamp))
			}
		}
		return nil
	}

	logger.LogInfo(ctx, fmt.Sprintf("任务 %s 差额结算：delta=%s（实际：%s，预扣：%s，%s）",
		task.TaskID,
		logger.LogQuota(quotaDelta),
		logger.LogQuota(actualQuota),
		logger.LogQuota(preConsumedQuota),
		reason,
	))

	// 调整资金来源
	applied, err := taskAdjustFunding(task, actualQuota)
	if err != nil {
		logger.LogError(ctx, "task settlement failed: "+err.Error())
		return err
	}
	task.Quota = actualQuota
	if !applied {
		return nil
	}
	taskAdjustTokenQuota(ctx, task, quotaDelta)

	// 提交阶段已经累计过一次请求；结算阶段只调整最终用量。
	model.UpdateUserUsedQuota(task.UserId, quotaDelta)
	model.UpdateChannelUsedQuota(task.ChannelId, quotaDelta)

	var logType int
	var logQuota int
	if quotaDelta > 0 {
		logType = model.LogTypeConsume
		logQuota = quotaDelta
	} else {
		logType = model.LogTypeRefund
		logQuota = -quotaDelta
	}
	other := taskBillingOther(task)
	other["task_id"] = task.TaskID
	other["pre_consumed_quota"] = preConsumedQuota
	other["actual_quota"] = actualQuota
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:         task.UserId,
		LogType:        logType,
		Content:        reason,
		ChannelId:      task.ChannelId,
		ModelName:      taskModelName(task),
		Quota:          logQuota,
		TokenId:        task.PrivateData.TokenId,
		Group:          task.Group,
		Other:          other,
		NodeName:       task.PrivateData.NodeName,
		CostAccounting: buildTaskCostAccountingInput(task, logType, logQuota),
	})
	return nil
}

// RecalculateTaskQuotaByTokens 根据实际 token 消耗重新计费（异步差额结算）。
// 当任务成功且返回了 totalTokens 时，根据模型倍率和分组倍率重新计算实际扣费额度，
// 与预扣费的差额进行补扣或退还。支持钱包和订阅计费来源。
func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, totalTokens int) {
	if totalTokens <= 0 {
		return
	}

	bc := task.PrivateData.BillingContext
	if !verifyTaskSaleSnapshot(ctx, task) {
		return
	}
	frozen := bc != nil && (bc.SaleSnapshotVersion == 1 || bc.TimeMultiplier > 0 || bc.CNYQuote != nil)
	var modelRatio, groupRatio float64
	if frozen {
		modelRatio, groupRatio = bc.ModelRatio, bc.GroupRatio
	} else {
		var ok bool
		modelRatio, ok, _ = ratio_setting.GetModelRatio(taskModelName(task))
		if !ok {
			return
		}
		group := task.Group
		if group == "" {
			user, err := model.GetUserById(task.UserId, false)
			if err != nil || user.Group == "" {
				return
			}
			group = user.Group
		}
		groupRatio, ok = ratio_setting.GetGroupGroupRatio(group, group)
		if !ok {
			groupRatio = ratio_setting.GetGroupRatio(group)
		}
	}
	if modelRatio <= 0 || groupRatio <= 0 {
		return
	}

	data := taskBillingContextPriceData(bc)
	var quota int
	var clamp *common.QuotaClamp
	if bc != nil && bc.CNYQuote != nil {
		if !bc.CNYQuote.Valid() || bc.CNYQuote.InputPerMillion == nil {
			logger.LogError(ctx, "invalid CNY token quote for task "+task.TaskID)
			return
		}
		units := decimal.NewFromInt(int64(totalTokens))
		if data != nil {
			units = data.ApplyOtherRatiosToDecimal(units)
		}
		quota, clamp = common.QuotaFromDecimalChecked(bc.CNYQuote.WholeQuota(units, groupRatio))
	} else {
		amount := float64(totalTokens) * modelRatio * groupRatio
		if data != nil {
			amount = data.ApplyOtherRatiosToFloat(amount)
		}
		quota, clamp = common.QuotaFromFloatChecked(amount)
	}
	// A known usage charge below one unit releases the frozen reservation.
	if quota == 0 && (!frozen || clamp != nil) {
		return
	}
	reason := fmt.Sprintf("token重算：tokens=%d, modelRatio=%g, groupRatio=%g", totalTokens, modelRatio, groupRatio)
	_ = recalculateTaskQuota(ctx, task, quota, reason, clamp)
}

// Legacy tasks intentionally retain their original settlement branches.
func verifyTaskSaleSnapshot(ctx context.Context, task *model.Task) bool {
	bc := task.PrivateData.BillingContext
	if bc == nil || bc.SaleSnapshotVersion == 0 {
		return true
	}
	valid := bc.SaleSnapshotVersion == 1 && bc.SaleBaseRatio != nil && *bc.SaleBaseRatio >= 0 && bc.TimeMultiplier >= 0
	switch bc.SaleRatioSource {
	case "channel":
		valid = valid && bc.SaleRuleVersion > 0 && *bc.SaleBaseRatio > 0
	case "customer", "group":
	default:
		valid = false
	}
	if valid {
		effective := *bc.SaleBaseRatio
		if bc.TimeMultiplier > 0 {
			effective = decimal.NewFromFloat(effective).Mul(decimal.NewFromFloat(bc.TimeMultiplier)).InexactFloat64()
		}
		valid = effective == bc.GroupRatio
	}
	if valid {
		return true
	}
	bc.SaleReconciliationRequired = true
	logger.LogError(ctx, "incomplete sale snapshot, reservation retained for reconciliation: "+task.TaskID)
	persistTaskPrivateData(ctx, task)
	return false
}
