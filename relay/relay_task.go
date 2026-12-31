package relay

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskSubmitResult struct {
	UpstreamTaskID   string
	TaskData         []byte
	Platform         constant.TaskPlatform
	Quota            int
	InitialStatus    model.TaskStatus
	PendingReconcile bool
	PreInsertedTask  *model.Task
	WriteResponse    func()
	//PerCallPrice   types.PriceData
}

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，重试时复用同一渠道并轮换 key），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError)
	}
	if !exist {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	// 锁定到原始任务的渠道（重试时复用同一渠道，轮换 key）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	info.LockedChannel = ch

	if originTask.ChannelId != info.ChannelId {
		key, _, newAPIError := ch.GetNextEnabledKey()
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode)
		}
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, ch.GetBaseURL())
		common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)
		common.SetContextKey(c, constant.ContextKeyChannelCostDiscount, ch.CostDiscount)
		common.SetContextKey(c, constant.ContextKeyChannelAvailability, ch.Availability)

		info.ChannelBaseUrl = ch.GetBaseURL()
		info.ChannelId = originTask.ChannelId
		info.ChannelType = ch.Type
		info.ApiKey = key
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]interface{}
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
	}

	return nil
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（仅首次）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 控制器负责 defer Refund 和成功后 Settle。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	preparationStartedAt := time.Now()
	if info.TaskRelayInfo != nil {
		info.RequestMetrics.Attempts++
	}
	info.InitChannelMeta(c)

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	if c.Request.URL.Path == constant.DashScopeVideoPath {
		if !constant.DashScopeChannelMatchesPath(info.ChannelType, c.Request.URL.Path) {
			return nil, service.TaskErrorWrapperLocal(errors.New("invalid DashScope channel"), "invalid_channel_type", http.StatusBadRequest)
		}
		platform = constant.TaskPlatformDashScope
	}
	if constant.IsVolcNativeRequestPath(c.Request.URL.Path) && info.ChannelType != constant.ChannelTypeVolcNative {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("this endpoint requires a Volc Native channel"), "invalid_channel_type", http.StatusBadRequest)
	}
	if constant.IsKling4NativeSubmitPath(c.Request.URL.Path) && info.ChannelType != constant.ChannelTypeKling {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("this endpoint requires a Kling channel"), "invalid_channel_type", http.StatusBadRequest)
	}
	adaptor := GetTaskAdaptor(platform)
	if adaptor == nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("invalid api platform: %s", platform), "invalid_api_platform", http.StatusBadRequest)
	}
	info.MediaPricing = billing_setting.MediaPricingFor(info.OriginModelName)
	adaptor.Init(info)
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	// 2.5 应用渠道的模型映射（与同步任务对齐）
	info.OriginModelName = modelName
	info.UpstreamModelName = modelName
	if err := helper.ModelMappedHelper(c, info, nil); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}

	// 3. 预生成公开 task ID（仅首次）
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}

	// 4. 价格计算与计费估算
	info.OriginModelName = modelName
	info.VideoPerSecondBilling = nil
	if info.MediaPricing == nil && billing_setting.MediaPricingFor(modelName) != nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("media model changed during submission"), "invalid_model", 400)
	}
	if info.MediaPricing != nil {
		if _, ok := adaptor.(channel.MediaReservationAdaptor); !ok || info.MediaPricing.Mode == billing_setting.MediaImage {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("unsupported video metering for channel"), "unsupported_media_pricing", 400)
		}
	} else if billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeVideoPerSecond {
		if taskErr := prepareVideoPerSecondBilling(c, info, adaptor, modelName); taskErr != nil {
			return nil, taskErr
		}
	} else {
		priceData, err := helper.ModelPriceHelperPerCall(c, info)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_price_error", http.StatusBadRequest)
		}
		info.PriceData = priceData

		// 5. 计费估算：让适配器根据用户请求提供 OtherRatios（时长、分辨率等）
		//    必须在 ModelPriceHelperPerCall 之后调用（它会重建 PriceData）。
		//    ResolveOriginTask 可能已在 remix 路径中预设了 OtherRatios，此处合并。
		if estimatedRatios := adaptor.EstimateBilling(c, info); len(estimatedRatios) > 0 {
			for k, v := range estimatedRatios {
				info.PriceData.AddOtherRatio(k, v)
			}
		}

		// 6. 将 OtherRatios 应用到基础额度（饱和转换，防止溢出成负数）
		if !common.StringsContains(constant.TaskPricePatches, modelName) {
			quotaWithRatios := info.PriceData.ApplyOtherRatiosToFloat(float64(info.PriceData.Quota))
			quota, clamp := common.QuotaFromFloatChecked(quotaWithRatios)
			info.PriceData.Quota = quota
			noteTaskQuotaClamp(info, clamp)
		}
	}

	// 7. 预扣费（首次预扣；若跨渠道/分组重试导致所需预扣额升高，追加补扣预留）
	if info.MediaPricing == nil && !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.ReserveAttempt(c, info, info.PriceData.Quota); apiErr != nil {
			taskErr := service.TaskErrorFromAPIError(apiErr)
			taskErr.SkipRetry = true
			return nil, taskErr
		}
	}

	if record, ok := common.GetContextKeyType[func()](c, constant.ContextKeyVideoTaskOriginalRecorder); ok {
		record()
	}

	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if info.TaskRelayInfo != nil {
		temporaryStorageMilliseconds, _ := common.GetContextKeyType[int64](c, constant.ContextKeyTemporaryMediaMilliseconds)
		newTemporaryStorageMilliseconds := temporaryStorageMilliseconds - info.RequestMetrics.TemporaryStorageMilliseconds
		if newTemporaryStorageMilliseconds < 0 {
			newTemporaryStorageMilliseconds = 0
		}
		preparationMilliseconds := time.Since(preparationStartedAt).Milliseconds() - newTemporaryStorageMilliseconds
		if preparationMilliseconds < 0 {
			preparationMilliseconds = 0
		}
		info.RequestMetrics.RequestPreparationMilliseconds += preparationMilliseconds
		info.RequestMetrics.TemporaryStorageMilliseconds = temporaryStorageMilliseconds
		info.RequestMetrics.UpstreamBodyBytes, _ = common.GetContextKeyType[int64](c, constant.ContextKeyVideoTaskUpstreamBodySize)
	}
	if err != nil {
		statusCode := http.StatusInternalServerError
		code := "build_request_failed"
		var statusError interface{ HTTPStatusCode() int }
		if errors.As(err, &statusError) {
			statusCode = statusError.HTTPStatusCode()
		}
		var codedError interface{ ErrorCode() string }
		if errors.As(err, &codedError) && codedError.ErrorCode() != "" {
			code = codedError.ErrorCode()
		}
		taskErr := service.TaskErrorWrapperLocal(err, code, statusCode)
		var noRetryError interface{ ShouldSkipRetry() bool }
		if errors.As(err, &noRetryError) && noRetryError.ShouldSkipRetry() {
			taskErr.SkipRetry = true
		}
		return nil, taskErr
	}
	if info.MediaPricing != nil {
		// Read the exact provider JSON after model mapping, conversion and overrides.
		body, err := io.ReadAll(requestBody)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "read_request_failed", 400)
		}
		usage, err := adaptor.(channel.MediaReservationAdaptor).MediaReservation(c, info, *info.MediaPricing, body)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "invalid_media_usage", 400)
		}
		ratio, err := helper.ResolveSaleRatio(c, info, info.GetChannelID())
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "pricing_store_error", 503)
		}
		if err = helper.PrepareMediaPrice(info, *info.MediaPricing, ratio, usage); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "invalid_media_price", 400)
		}
		if !info.PriceData.FreeModel {
			if e := service.ReserveAttempt(c, info, info.PriceData.Quota); e != nil {
				return nil, service.TaskErrorFromAPIError(e)
			}
		}
		requestBody = bytes.NewReader(body)
		info.MediaBilling.Status = "reserved"
	}
	// 9. 发送请求
	lifecycle, hasLifecycle := adaptor.(channel.TaskSubmitLifecycle)
	var preInsertedTask *model.Task
	if model.DB != nil && (info.MediaBilling != nil || hasLifecycle && platform != constant.TaskPlatformDashScope) {
		preInsertedTask = initPreSubmitTask(c, platform, info)
		if err := model.DB.Create(preInsertedTask).Error; err != nil {
			return nil, &dto.TaskError{
				Code:       "task_persist_failed",
				Message:    "failed to persist task submission intent",
				StatusCode: http.StatusInternalServerError,
				LocalError: true,
				SkipRetry:  true,
				Error:      err,
			}
		}
	}

	upstreamStartedAt := time.Now()
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if info.TaskRelayInfo != nil {
		info.RequestMetrics.UpstreamRequestMilliseconds += time.Since(upstreamStartedAt).Milliseconds()
	}
	if info.MediaBilling != nil {
		result := &TaskSubmitResult{Platform: platform, Quota: info.PriceData.Quota, PreInsertedTask: preInsertedTask}
		var taskErr *dto.TaskError
		if hasLifecycle {
			result.UpstreamTaskID, result.TaskData, result.InitialStatus, result.PendingReconcile, taskErr = lifecycle.HandleSubmitResult(c, resp, err, info)
			result.WriteResponse = func() { lifecycle.WriteSubmitResponse(c, info, result.TaskData) }
		} else if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
			code := http.StatusBadGateway
			if resp != nil {
				code = resp.StatusCode
				if resp.Body != nil {
					resp.Body.Close()
				}
			}
			taskErr = service.TaskErrorWrapper(fmt.Errorf("media submission failed"), "media_submission_failed", code)
		} else {
			result.UpstreamTaskID, result.TaskData, taskErr = adaptor.DoResponse(c, resp, info)
		}
		if taskErr == nil && result.UpstreamTaskID != "" {
			return result, nil
		}
		if taskErr != nil && !result.PendingReconcile && err == nil && resp != nil && (service.DefiniteMediaRejection(resp.StatusCode) || taskErr.LocalError && taskErr.Code == "task_failed") {
			cleanupPreSubmitTask(preInsertedTask)
			return nil, taskErr
		}
		info.MediaBilling.Status = "review"
		result.PendingReconcile = true
		return result, &dto.TaskError{Code: "submission_unknown", Message: "Submission status unknown. Do not retry automatically.", StatusCode: 502, SkipRetry: true, Data: map[string]any{"task_id": info.PublicTaskID}, Error: fmt.Errorf("unverified media submission")}
	}
	if hasLifecycle {
		upstreamTaskID, taskData, initialStatus, pendingReconcile, taskErr := lifecycle.HandleSubmitResult(c, resp, err, info)
		if taskErr != nil && !pendingReconcile {
			cleanupPreSubmitTask(preInsertedTask)
			return nil, taskErr
		}

		finalQuota := info.PriceData.Quota
		if taskErr == nil && info.VideoPerSecondBilling == nil {
			if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, taskData); len(adjustedRatios) > 0 {
				if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
					finalQuota = adjustedQuota
					info.PriceData.ReplaceOtherRatios(adjustedRatios)
					info.PriceData.Quota = finalQuota
				}
			}
		}

		otherRatios := info.PriceData.OtherRatios()
		if otherRatios == nil {
			otherRatios = map[string]float64{}
		}
		ratiosJSON, _ := common.Marshal(otherRatios)
		c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))

		result := &TaskSubmitResult{
			UpstreamTaskID:   upstreamTaskID,
			TaskData:         taskData,
			Platform:         platform,
			Quota:            finalQuota,
			InitialStatus:    initialStatus,
			PendingReconcile: pendingReconcile,
			PreInsertedTask:  preInsertedTask,
		}
		if taskErr == nil {
			result.WriteResponse = func() {
				lifecycle.WriteSubmitResponse(c, info, taskData)
			}
		}
		return result, taskErr
	}

	if err != nil {
		return nil, service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	if resp != nil && resp.StatusCode != http.StatusOK {
		responseBody, _ := io.ReadAll(resp.Body)
		return nil, service.TaskErrorWrapper(fmt.Errorf("%s", string(responseBody)), "fail_to_fetch_task", resp.StatusCode)
	}

	// 10. 返回 OtherRatios 给下游（header 必须在 DoResponse 写 body 之前设置）
	otherRatios := info.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	ratiosJSON, _ := common.Marshal(otherRatios)
	c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))

	// 11. 解析响应
	upstreamTaskID, taskData, taskErr := adaptor.DoResponse(c, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if info.VideoPerSecondBilling == nil {
		if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, taskData); len(adjustedRatios) > 0 {
			if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
				// 基于调整后的 ratios 重新计算 quota
				finalQuota = adjustedQuota
				info.PriceData.ReplaceOtherRatios(adjustedRatios)
				info.PriceData.Quota = finalQuota
			}
		}
	}

	return &TaskSubmitResult{
		UpstreamTaskID: upstreamTaskID,
		TaskData:       taskData,
		Platform:       platform,
		Quota:          finalQuota,
	}, nil
}

func prepareVideoPerSecondBilling(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	adaptor channel.TaskAdaptor,
	modelName string,
) *dto.TaskError {
	if info.VideoQuote == nil {
		info.VideoQuote, _ = billing_setting.ResolveVideoPricingSnapshot(modelName)
	}
	snapshot := info.VideoQuote
	if snapshot == nil {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("model %q has video_per_second billing enabled without valid pricing configuration", modelName),
			"video_pricing_not_configured",
			http.StatusBadRequest,
		)
	}
	videoAdaptor, ok := adaptor.(channel.VideoPerSecondBillingAdaptor)
	if !ok {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("channel %s does not support video_per_second billing", adaptor.GetChannelName()),
			"unsupported_video_billing_channel",
			http.StatusBadRequest,
		)
	}
	estimate, taskErr := videoAdaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
	if taskErr != nil {
		return taskErr
	}
	rate, ok := snapshot.RateForResolution(estimate.SentResolution)
	if !ok {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second pricing has no rate configured for model %q at resolution %s", modelName, estimate.SentResolution),
			"video_pricing_resolution_not_configured",
			http.StatusBadRequest,
		)
	}

	groupRatioInfo, err := helper.ResolveSaleRatio(c, info, info.GetChannelID())
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "pricing_store_error", http.StatusServiceUnavailable)
	}
	quota, clamp, err := billing_setting.CalculateVideoPerSecondQuota(
		estimate.PreConsumeOutputSeconds,
		estimate.PreConsumeInputSeconds,
		estimate.HasInputVideo,
		rate,
		groupRatioInfo.GroupRatio,
	)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "video_billing_calculation_error", http.StatusBadRequest)
	}
	if clamp != nil {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("computed video pre-consume quota exceeds maximum allowed limit"),
			"quota_overflow",
			http.StatusBadRequest,
		)
	}

	freeModel := false
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		if groupRatioInfo.GroupRatio == 0 || snapshot.IsCompletelyFree() {
			quota = 0
			freeModel = true
		}
	}

	info.PriceData = hosttypes.PriceData{
		FreeModel:         freeModel,
		ModelPrice:        rate.OutputUSD(),
		GroupRatioInfo:    groupRatioInfo,
		UsePrice:          false,
		Quota:             quota,
		QuotaToPreConsume: quota,
	}
	info.VideoPerSecondBilling = &relaycommon.VideoPerSecondBillingState{
		PricingSnapshot: snapshot,
		Estimate:        estimate,
		PreConsumeRate:  rate,
		PreConsumeQuota: quota,
	}
	return nil
}

// BuildTaskBillingContext snapshots the billing context from RelayInfo onto a Task.
func BuildTaskBillingContext(info *relaycommon.RelayInfo) *model.TaskBillingContext {
	bc := &model.TaskBillingContext{
		MediaBilling:    info.MediaBilling,
		SaleSnapshot:    info.PriceData.GroupRatioInfo.SaleSnapshot,
		CNYQuote:        info.CNYQuote,
		ModelPrice:      info.PriceData.ModelPrice,
		GroupRatio:      info.PriceData.GroupRatioInfo.GroupRatio,
		ModelRatio:      info.PriceData.ModelRatio,
		OtherRatios:     info.PriceData.OtherRatios(),
		OriginModelName: info.OriginModelName,
		PerCallBilling:  common.StringsContains(constant.TaskPricePatches, info.OriginModelName) || info.PriceData.UsePrice,
		CostDiscount:    info.CostDiscount,
	}
	if info.TimePrice != nil {
		bc.TimeMultiplier = info.TimePrice.Multiplier
	}
	if vb := info.VideoPerSecondBilling; vb != nil && vb.PricingSnapshot != nil && vb.Estimate != nil {
		rates := make(map[string]billing_setting.VideoPerSecondRate, len(vb.PricingSnapshot.Rates))
		for res, rate := range vb.PricingSnapshot.Rates {
			rates[res] = rate
		}
		var defaultRate *billing_setting.VideoPerSecondRate
		if vb.PricingSnapshot.Default != nil {
			copied := *vb.PricingSnapshot.Default
			defaultRate = &copied
		}
		bc.PerCallBilling = false
		bc.VideoBilling = &model.VideoPerSecondBillingContext{
			Rates:                   rates,
			DefaultRate:             defaultRate,
			SentResolution:          vb.Estimate.SentResolution,
			RequestedOutputSeconds:  vb.Estimate.RequestedOutputSeconds,
			OutputAutoDuration:      vb.Estimate.OutputAutoDuration,
			PreConsumeOutputSeconds: vb.Estimate.PreConsumeOutputSeconds,
			HasInputVideo:           vb.Estimate.HasInputVideo,
			InputVideoCount:         vb.Estimate.InputVideoCount,
			ProbedInputVideoSeconds: vb.Estimate.ProbedInputVideoSeconds,
			PreConsumeInputSeconds:  vb.Estimate.PreConsumeInputSeconds,
			InputDurationSource:     vb.Estimate.InputDurationSource,
			PreConsumeQuota:         info.PriceData.Quota,
		}
	}
	return bc
}

func initPreSubmitTask(c *gin.Context, platform constant.TaskPlatform, info *relaycommon.RelayInfo) *model.Task {
	task := model.InitTask(platform, info)
	task.PrivateData.UpstreamTaskID = info.PublicTaskID
	task.PrivateData.BillingSource = info.BillingSource
	task.PrivateData.SubscriptionId = info.SubscriptionId
	task.PrivateData.TokenId = info.TokenId
	task.PrivateData.NodeName = common.NodeName
	task.PrivateData.BillingContext = BuildTaskBillingContext(info)
	task.Quota = info.PriceData.Quota
	task.Action = info.Action
	task.Properties.RequestID = c.GetString(common.RequestIdKey)
	task.WebhookVersion = 1
	return task
}

func cleanupPreSubmitTask(task *model.Task) {
	if task == nil || task.ID == 0 || model.DB == nil {
		return
	}
	_ = model.DB.Where("id = ? AND status = ?", task.ID, model.TaskStatusNotStart).Delete(&model.Task{}).Error
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := info.PriceData.RemoveOtherRatiosFromFloat(float64(info.PriceData.Quota))
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	// 应用新的 ratios
	result := priceData.ApplyOtherRatiosToFloat(baseQuota)
	quota, clamp := common.QuotaFromFloatChecked(result)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeSunoFetchByID:  sunoFetchByIDRespBodyBuilder,
	relayconstant.RelayModeSunoFetch:      sunoFetchRespBodyBuilder,
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func sunoFetchRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	userId := c.GetInt("id")
	var condition = struct {
		IDs    []any  `json:"ids"`
		Action string `json:"action"`
	}{}
	err := c.BindJSON(&condition)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "invalid_request", http.StatusBadRequest)
		return
	}
	var tasks []any
	if len(condition.IDs) > 0 {
		taskModels, err := model.GetByTaskIds(userId, condition.IDs)
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "get_tasks_failed", http.StatusInternalServerError)
			return
		}
		for _, task := range taskModels {
			tasks = append(tasks, TokenFacingTaskDto(task))
		}
	} else {
		tasks = make([]any, 0)
	}
	respBody, err = common.Marshal(dto.TaskResponse[[]any]{
		Code: "success",
		Data: tasks,
	})
	return
}

func sunoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("id")
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: TokenFacingTaskDto(originTask),
	})
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	var originTask *model.Task
	var exist bool
	var err error
	if c.GetInt("role") >= common.RoleAdminUser {
		originTask, exist, err = model.GetByTaskIdForAdmin(taskId)
	} else {
		originTask, exist, err = model.GetByTaskId(userId, taskId)
	}
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")

	// Gemini/Vertex/Ali 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	converter, hasVideoUsage := GetTaskAdaptor(originTask.Platform).(channel.VideoTaskUsageConverter)
	if originTask.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeBGWHCM)) {
		respBody, err = marshalBGWHCMGenericTaskResponse(originTask, converter)
	} else {
		// Preserve the existing TaskDto shape when an upstream realtime query fails.
		legacy := TokenFacingTaskDto(originTask)
		var data any = legacy
		if hasVideoUsage {
			data = struct {
				*dto.TaskDto
				Usage        *relaykitdto.VideoTaskUsage `json:"usage"`
				LastFrameURL string                      `json:"last_frame_url,omitempty"`
			}{legacy, videoQueryUsage(originTask, converter), aliLastFrame(originTask)}
		}
		respBody, err = common.Marshal(dto.TaskResponse[any]{
			Code: "success",
			Data: data,
		})
	}
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

func marshalBGWHCMGenericTaskResponse(task *model.Task, converter channel.VideoTaskUsageConverter) ([]byte, error) {
	modelName := task.Properties.OriginModelName
	if modelName == "" {
		modelName = task.Properties.UpstreamModelName
	}
	resultURL := ""
	if task.Status == model.TaskStatusSuccess {
		// Read PrivateData.ResultURL directly so FailReason is never exposed as a URL.
		resultURL = strings.TrimSpace(task.PrivateData.ResultURL)
	}
	var errVal any
	failReason := ""
	if task.Status == model.TaskStatusFailure {
		failReason = strings.TrimSpace(task.FailReason)
		if failReason == "" {
			failReason = "task failed"
		}
		errVal = failReason
	}
	out := map[string]any{
		"task_id":    task.TaskID,
		"model_name": modelName,
		"status":     mapTaskStatusToSimple(task.Status),
		"progress":   task.Progress,
		"format":     "mp4",
		"url":        resultURL,
		"result_url": resultURL,
		"error":      errVal,
		"metadata":   nil,
		"usage":      videoQueryUsage(task, converter),
	}
	if task.Status == model.TaskStatusSuccess {
		if gjson.GetBytes(task.Data, "output_format").String() == "mov" {
			out["format"] = "mov"
		}
		if frame := gjson.GetBytes(task.Data, "last_frame_url").String(); frame != "" {
			out["last_frame_url"] = frame
		}
	}
	if failReason != "" {
		out["fail_reason"] = failReason
	}
	return common.Marshal(dto.TaskResponse[any]{Code: "success", Data: out})
}

func videoQueryUsage(task *model.Task, converter channel.VideoTaskUsageConverter) *relaykitdto.VideoTaskUsage {
	if task.Status != model.TaskStatusSuccess {
		return nil
	}
	if converter != nil {
		if usage := converter.VideoQueryUsage(task); usage != nil {
			return usage
		}
	}
	return &relaykitdto.VideoTaskUsage{}
}

func aliLastFrame(task *model.Task) string {
	if task.Status != model.TaskStatusSuccess || !task.UsesDashScopeVideo() {
		return ""
	}
	frame := gjson.GetBytes(task.Data, "output.last_frame_url").String()
	if !wan3common.ValidLastFrameURL(frame) {
		return ""
	}
	return frame
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex/Ali 任务状态。
// 仅当渠道类型支持实时查询时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(task *model.Task, isOpenAIVideoAPI bool) []byte {
	if task.Platform == constant.TaskPlatformDashScope || task.IsDashScopeDraft() {
		return nil
	}
	dashScope := task.UsesDashScopeVideo()
	if dashScope && (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) {
		// Preserve the live response shape when serving a completed Ali
		// task locally. Legacy records without a stored URL use TaskDto.
		if !isOpenAIVideoAPI && task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAli)) && task.Status == model.TaskStatusSuccess && task.PrivateData.ResultURL != "" {
			return marshalRealtimeVideo(task, GetTaskAdaptor(task.Platform), task.Data)
		}
		return nil
	}
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	bgHappy := channelModel.Type == constant.ChannelTypeBGWHCM && strings.HasPrefix(task.GetUpstreamTaskID(), model.BGWHCMDashScopePrefix)
	if !bgHappy && channelModel.Type != constant.ChannelTypeVertexAi &&
		channelModel.Type != constant.ChannelTypeGemini &&
		channelModel.Type != constant.ChannelTypeAli {
		return nil
	}

	baseURL := constant.ChannelBaseURLs[channelModel.Type]
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}

	key := task.PrivateData.Key
	if key == "" {
		key, _, _ = channelModel.GetNextEnabledKey()
	}
	if key == "" {
		return nil
	}

	resp, err := adaptor.FetchTask(baseURL, key, map[string]any{
		"task_id":   task.GetUpstreamTaskID(),
		"action":    task.Action,
		"dashscope": dashScope,
		"realtime":  true,
	}, proxy)
	if errors.Is(err, ali.ErrQueryBusy) && !bgHappy && !isOpenAIVideoAPI {
		return marshalRealtimeVideo(task, adaptor, task.Data)
	}
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(body)
	if err != nil || ti == nil {
		return nil
	}

	if bgHappy {
		// Only the background worker persists transitions and settles the task.
		// Never expose the upstream ID, account data or raw prompt.
		sanitizer, ok := adaptor.(channel.TaskDataSanitizer)
		if !ok || ti.TaskID != task.GetUpstreamTaskID() {
			return nil
		}
		task.Data = sanitizer.SanitizeTaskData(task.TaskID, body)
		task.Status = model.TaskStatus(ti.Status)
		if ti.Progress != "" {
			task.Progress = ti.Progress
		}
		task.PrivateData.ResultURL = ti.Url
		task.FailReason = ti.Reason
		return nil
	}
	snap := task.Snapshot()

	// 将上游最新状态更新到 task
	if ti.Status != "" {
		task.Status = model.TaskStatus(ti.Status)
	}
	if ti.Progress != "" {
		task.Progress = ti.Progress
	}
	if ti.Reason != "" {
		task.FailReason = ti.Reason
	}
	task.Data = append(task.Data[:0], body...)
	if strings.HasPrefix(ti.Url, "data:") {
		// data: URI — kept in Data, not ResultURL
	} else if ti.Url != "" {
		task.PrivateData.ResultURL = ti.Url
	} else if task.Status == model.TaskStatusSuccess {
		// No URL from adaptor — construct proxy URL using public task ID
		task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
	}

	// A dashboard read must not win the terminal-state CAS because the polling
	// service owns settlement/refund when a task first reaches a terminal state.
	// The fresh terminal result is still returned from this in-memory snapshot.
	isNewTerminalState := (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) &&
		snap.Status != task.Status
	if !dashScope && !isNewTerminalState && !snap.Equal(task.Snapshot()) {
		_, _ = task.UpdateWithStatus(snap.Status)
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	return marshalRealtimeVideo(task, adaptor, body)
}

func marshalRealtimeVideo(task *model.Task, adaptor channel.TaskAdaptor, body []byte) []byte {
	format := detectVideoFormat(body)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      task.GetResultURL(),
	}
	if converter, ok := adaptor.(channel.VideoTaskUsageConverter); ok {
		modelName := task.Properties.OriginModelName
		if modelName == "" {
			modelName = task.Properties.UpstreamModelName
		}
		out["model_name"] = modelName
		out["progress"] = task.Progress
		out["result_url"] = ""
		if task.Status == model.TaskStatusSuccess {
			out["result_url"] = task.GetResultURL()
		}
		out["usage"] = videoQueryUsage(task, converter)
		if frame := aliLastFrame(task); frame != "" {
			out["last_frame_url"] = frame
		}
		if gjson.GetBytes(task.Data, "output.output_format").String() == "mov" {
			out["format"] = "mov"
		}
	}
	respBody, _ := common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

// TokenFacingTaskDto rewrites private upstream task IDs for API-token callers
// and keeps only the requested task in a Kling batch response.
func TokenFacingTaskDto(task *model.Task) *dto.TaskDto {
	result := TaskModel2Dto(task)
	upstreamID := task.GetUpstreamTaskID()
	if upstreamID == "" || upstreamID == task.TaskID || len(result.Data) == 0 {
		return result
	}
	data := []byte(result.Data)
	keys := []string{"id", "task_id"}
	if string(task.Platform) == strconv.Itoa(constant.ChannelTypeKling) || task.Platform == "kling" {
		keys = append(keys, "data.id", "data.task_id")
		if entries := gjson.GetBytes(data, "data"); entries.IsArray() {
			publicEntries := []byte("[]")
			for _, entry := range entries.Array() {
				if entry.Get("id").String() != upstreamID {
					continue
				}
				patched, err := sjson.Set(entry.Raw, "id", task.TaskID)
				if err == nil {
					publicEntries = []byte("[" + patched + "]")
				}
				break
			}
			patched, err := sjson.SetRawBytes(data, "data", publicEntries)
			if err != nil {
				result.Data = nil
				return result
			}
			data = patched
		}
	}
	for _, key := range keys {
		value := gjson.GetBytes(data, key)
		if value.Type != gjson.String || value.String() != upstreamID {
			continue
		}
		patched, err := sjson.SetBytes(data, key, task.TaskID)
		if err != nil {
			continue
		}
		data = patched
	}
	result.Data = data
	return result
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	properties := task.Properties
	properties.RequestBody = nil
	modelName := properties.OriginModelName
	if modelName == "" {
		modelName = properties.UpstreamModelName
	}
	return &dto.TaskDto{
		ID:                   task.ID,
		CreatedAt:            task.CreatedAt,
		UpdatedAt:            task.UpdatedAt,
		TaskID:               task.TaskID,
		Platform:             string(task.Platform),
		UserId:               task.UserId,
		Group:                task.Group,
		ChannelId:            task.ChannelId,
		Quota:                task.Quota,
		Action:               task.Action,
		Status:               string(task.Status),
		FailReason:           task.FailReason,
		ResultURL:            task.GetResultURL(),
		SubmitTime:           task.SubmitTime,
		StartTime:            task.StartTime,
		FinishTime:           task.FinishTime,
		Progress:             task.Progress,
		Properties:           properties,
		RequestBodyAvailable: task.RequestBodyAvailable || len(task.Properties.RequestBody) > 0,
		RequestMetrics:       task.Properties.RequestMetrics,
		Username:             task.Username,
		ModelName:            modelName,
		Data:                 task.Data,
	}
}
