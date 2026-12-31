package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	moonshotfacade "github.com/QuantumNous/new-api/relay/facade/moonshot"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func captureVideoTaskRequestBody(channelType int, storage common.BodyStorage) ([]byte, error) {
	if !constant.ShouldStoreVideoTaskRequestBody(channelType) {
		return nil, nil
	}
	if storage.Size() > model.MaxTaskRequestBodyBytes {
		return nil, model.ErrTaskRequestBodyTooLarge
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	var requestBody any
	if err = common.Unmarshal(body, &requestBody); err != nil {
		return nil, err
	}
	return append([]byte(nil), body...), nil
}

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			// Streaming handlers own protocol errors once response bytes have
			// been sent. Appending a JSON response would corrupt that stream.
			if relayFormat != types.RelayFormatOpenAIRealtime {
				if c.Writer.Written() {
					return
				}
				// Upstream request setup may have prepared SSE headers before
				// returning a non-stream HTTP error. Send that error as JSON.
				helper.ResetEventStreamHeaders(c)
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	hyImage := c.GetString("original_model") == common.HyImageModel
	if hyImage && relayFormat != types.RelayFormatOpenAIImage {
		newAPIError = types.NewErrorWithStatusCode(errors.New("hy-image-v3.5 requires /v1/images/generations"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
		return
	}
	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else if hyImage || c.GetString("agent_session_id") != "" {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}
	if moonshotfacade.Enabled(c) {
		if err = moonshotfacade.NormalizeRequest(c, relayFormat, request); err != nil {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			return
		}
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)
	relayInfo.MediaPricing = billing_setting.MediaPricingFor(relayInfo.OriginModelName)
	if queued, ok := c.Get(agentImageBillingTask); ok {
		task := queued.(*model.Task)
		if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil && bc.MediaBilling.Status == "queued" {
			relayInfo.MediaBilling = bc.MediaBilling
			relayInfo.MediaPricing = &bc.MediaBilling.Pricing
			relayInfo.PricingTime = time.Unix(task.SubmitTime, 0)
			relayInfo.TimePrice = &billing_setting.TimePrice{Multiplier: bc.MediaBilling.Time}
		}
	}
	if relayInfo.MediaPricing != nil && (relayFormat != types.RelayFormatOpenAIImage || relayInfo.MediaPricing.Mode != billing_setting.MediaImage) {
		newAPIError = types.NewErrorWithStatusCode(errors.New("unsupported media pricing for this endpoint"), types.ErrorCodeModelPriceError, 400, types.ErrOptionWithSkipRetry())
		return
	}

	if c.GetString(model.RequestedOutputType) == "image" && c.GetString("agent_session_id") == "background" {
		relayInfo.ForcePreConsume = true
	}
	defer func() {
		// A dispatched Hy image may still be billable after a timeout. Its
		// order owns settlement and release, including provider rejection.
		if relayInfo.MediaBilling != nil && relayInfo.MediaBilling.Status == "dispatched" {
			service.RecordUncertainMediaImage(c, relayInfo)
			if queued, ok := c.Get(agentImageBillingTask); ok {
				task := queued.(*model.Task)
				task.Quota = relayInfo.FinalPreConsumedQuota
				task.PrivateData.BillingContext = relay.BuildTaskBillingContext(relayInfo)
			}
			return
		}
		if hyImage {
			return
		}
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		addUsedChannel(c, channel.Id)
		ratio, priceErr := helper.ResolveSaleRatio(c, relayInfo, channel.Id)
		if priceErr != nil {
			newAPIError = types.NewErrorWithStatusCode(priceErr, types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			break
		}
		if relayInfo.MediaPricing != nil {
			// The final converted body, including overrides, determines the reservation.
			relayInfo.PriceData.GroupRatioInfo = ratio
			newAPIError = nil
		} else if relayInfo.TieredBillingSnapshot != nil {
			// Keep the original expression and request input across retries.
			relayInfo.PriceData.GroupRatioInfo = ratio
			newAPIError = service.PrepareTieredBillingForSelectedGroup(c, relayInfo)
		} else {
			price, priceErr := helper.ModelPriceWithRatio(c, relayInfo, tokens, meta, ratio)
			if priceErr != nil {
				newAPIError = types.NewErrorWithStatusCode(priceErr, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				break
			}
			newAPIError = nil
			// Hy validates the image channel before reserving through its order.
			if !hyImage && !price.FreeModel && (relayInfo.Billing == nil || relayInfo.ChannelPricing) {
				newAPIError = service.ReserveAttempt(c, relayInfo, price.QuotaToPreConsume)
			}
		}
		if newAPIError != nil {
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}

		if newAPIError == nil {
			relayInfo.LastError = nil
			if raw, ok := c.Get(agentImageBillingTask); ok {
				task := raw.(*model.Task)
				if relayInfo.MediaBilling != nil {
					task.Quota = relayInfo.PriceData.Quota
				}
				task.Group = relayInfo.UsingGroup
				task.ChannelId = channel.Id
				task.PrivateData.BillingSource = relayInfo.BillingSource
				task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
				task.PrivateData.BillingContext = relay.BuildTaskBillingContext(relayInfo)
			}
			if c.GetString("agent_session_id") != "" {
				// A client can disconnect after the terminal SSE event while billing
				// finishes. For streams, use the scanner outcome, not a late cancellation.
				success := c.Request.Context().Err() == nil
				if stream := relayInfo.StreamStatus; stream != nil {
					success = stream.IsNormalEnd() && !stream.HasErrors()
				}
				c.Set("agent_relay_success", success)
			}
			return
		}

		if hyImage || relayInfo.MediaPricing != nil {
			// Retrying after dispatch could generate and charge for a second image.
			return
		}
		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)

		if !shouldRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	available := service.SelectedChannelAvailable(c)
	if _, pinned := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); pinned && !available {
		return nil, types.NewErrorWithStatusCode(errors.New("specified channel outside availability window"), types.ErrorCodeGetChannelFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if info.ChannelMeta == nil && available {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.UsingGroup = selectGroup

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	// A new upstream attempt cannot replace output already delivered to the
	// client, including an SSE heartbeat that committed the response headers.
	if c.Writer.Written() || c.Request.Context().Err() != nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := c.GetInt("channel_id")
		other := make(map[string]interface{})
		if c.Request != nil && c.Request.URL != nil {
			other["request_path"] = c.Request.URL.Path
		}
		other["error_type"] = err.GetErrorType()
		other["error_code"] = err.GetErrorCode()
		other["status_code"] = err.StatusCode
		other["channel_id"] = channelId
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
		if common.GetContextKeyBool(c, constant.ContextKeyVideoTaskRequestBodyStored) {
			other["is_task"] = true
			other["request_body_available"] = true
			if taskID := common.GetContextKeyString(c, constant.ContextKeyVideoTaskPublicID); taskID != "" {
				other["task_id"] = taskID
			}
		}
		if common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted) {
			other["temporary_media_converted"] = true
			if count := common.GetContextKeyInt(c, constant.ContextKeyTemporaryMediaConvertedCount); count > 0 {
				other["temporary_media_converted_count"] = count
			}
		}
		if requestMetrics, ok := common.GetContextKeyType[hosttypes.TaskRequestMetrics](c, constant.ContextKeyTaskRequestMetrics); ok && requestMetrics.HasData() {
			other["request_metrics"] = requestMetrics
		}
		adminInfo := make(map[string]interface{})
		adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		if isMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		}
		service.AppendChannelAffinityAdminInfo(c, adminInfo)
		other["admin_info"] = adminInfo
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	var requestBodyToStore []byte
	requestBodyStored := false
	acceptedOrUnknownUpstream := false
	defer func() {
		if taskErr != nil && !acceptedOrUnknownUpstream && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			if !lockedCh.Availability.Available(time.Now()) {
				taskErr = service.TaskErrorWrapperLocal(errors.New("origin channel outside availability window"), "channel_unavailable", http.StatusServiceUnavailable)
				break
			}
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		if relayInfo.TaskRelayInfo != nil {
			relayInfo.RequestMetrics.RequestBodyBytes, _ = common.GetContextKeyType[int64](c, constant.ContextKeyRequestBodyBytes)
			relayInfo.RequestMetrics.BodyReadMilliseconds, _ = common.GetContextKeyType[int64](c, constant.ContextKeyRequestBodyReadMilliseconds)
		}
		externalSnapshots := false
		if constant.ShouldStoreVideoTaskRequestBody(channel.Type) {
			externalSnapshots = storageService.RequestSnapshotPolicyEnabled()
		}
		common.SetContextKey(c, constant.ContextKeyVideoTaskOriginalRecorder, nil)
		common.SetContextKey(c, constant.ContextKeyVideoTaskSnapshotRecorder, nil)
		common.SetContextKey(c, constant.ContextKeyVideoTaskRequestEvidence, nil)
		common.SetContextKey(c, constant.ContextKeyVideoTaskUpstreamBodySize, int64(0))
		common.SetContextKey(c, constant.ContextKeyVideoTaskUpstreamCaptured, false)
		common.SetContextKey(c, constant.ContextKeyVideoTaskExternalSnapshots, externalSnapshots)
		if externalSnapshots {
			common.SetContextKey(c, constant.ContextKeyVideoTaskOriginalRecorder, func() {
				if !common.GetContextKeyBool(c, constant.ContextKeyVideoTaskOriginalCaptured) {
					reader, captureErr := bodyStorage.NewReader()
					if captureErr == nil {
						captureErr = storageService.CaptureRequestSnapshot(storageService.SnapshotCapture{
							TaskID: relayInfo.PublicTaskID, RequestID: c.GetString(common.RequestIdKey), Kind: "original",
							NodeName: common.NodeName, UserID: relayInfo.UserId, Evidence: model.TaskRequestEvidence{Version: model.TaskRequestEvidenceVersion},
						}, reader, bodyStorage.Size())
						_ = reader.Close()
					}
					if captureErr != nil {
						logger.LogError(c, "original snapshot capture failed: "+captureErr.Error())
					} else {
						common.SetContextKey(c, constant.ContextKeyVideoTaskOriginalCaptured, true)
						common.SetContextKey(c, constant.ContextKeyVideoTaskRequestBodyStored, true)
					}
				}
			})
			common.SetContextKey(c, constant.ContextKeyVideoTaskSnapshotRecorder, func(body []byte) {
				evidence := model.ExtractTaskRequestEvidence(body)
				common.SetContextKey(c, constant.ContextKeyVideoTaskRequestEvidence, evidence)
				captureErr := storageService.CaptureRequestSnapshot(storageService.SnapshotCapture{
					TaskID: relayInfo.PublicTaskID, RequestID: c.GetString(common.RequestIdKey), Kind: "upstream",
					NodeName: common.NodeName, UserID: relayInfo.UserId, Evidence: evidence,
				}, bytes.NewReader(body), int64(len(body)))
				if captureErr != nil {
					logger.LogError(c, "upstream snapshot capture failed: "+captureErr.Error())
				} else {
					common.SetContextKey(c, constant.ContextKeyVideoTaskUpstreamCaptured, true)
					common.SetContextKey(c, constant.ContextKeyVideoTaskRequestBodyStored, true)
				}
			})
			requestBodyToStore, bodyErr = nil, nil
		} else {
			requestBodyToStore, bodyErr = captureVideoTaskRequestBody(channel.Type, bodyStorage)
		}
		if bodyErr != nil {
			statusCode := http.StatusBadRequest
			if errors.Is(bodyErr, model.ErrTaskRequestBodyTooLarge) {
				statusCode = http.StatusRequestEntityTooLarge
			}
			taskErr = service.TaskErrorWrapperLocal(bodyErr, "persist_request_body_failed", statusCode)
			break
		}
		common.SetContextKey(c, constant.ContextKeyVideoTaskOriginalRequestBody, string(requestBodyToStore))
		common.SetContextKey(c, constant.ContextKeyVideoTaskUpstreamRequestBody, "")
		common.SetContextKey(c, constant.ContextKeyTemporaryMediaConverted, false)
		common.SetContextKey(c, constant.ContextKeyTemporaryMediaConvertedCount, 0)
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if relayInfo.TaskRelayInfo != nil {
			requestReceivedAt := common.GetContextKeyTime(c, constant.ContextKeyRequestReceivedTime)
			if requestReceivedAt.IsZero() {
				requestReceivedAt = relayInfo.StartTime
			}
			relayInfo.RequestMetrics.TotalMilliseconds = time.Since(requestReceivedAt).Milliseconds()
			common.SetContextKey(c, constant.ContextKeyTaskRequestMetrics, relayInfo.RequestMetrics)
		}
		if relayInfo.PublicTaskID != "" {
			common.SetContextKey(c, constant.ContextKeyVideoTaskPublicID, relayInfo.PublicTaskID)
		}
		if !externalSnapshots && relayInfo.PublicTaskID != "" && len(requestBodyToStore) > 0 {
			upstreamRequestBody := []byte(common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody))
			if storeErr := model.SaveTaskRequestSnapshots(relayInfo.PublicTaskID, c.GetString(common.RequestIdKey), requestBodyToStore, upstreamRequestBody); storeErr != nil {
				logger.LogError(c, "failed to store task request body: "+storeErr.Error())
			} else {
				requestBodyStored = true
				common.SetContextKey(c, constant.ContextKeyVideoTaskRequestBodyStored, true)
			}
		}
		if taskErr == nil {
			break
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if relayInfo.MediaPricing != nil || !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功或提交结果未知待核对：结算 + 日志 + 持久化任务 ──
	if taskErr == nil || (result != nil && result.PendingReconcile) {
		acceptedOrUnknownUpstream = true
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := result.PreInsertedTask
		if task == nil {
			task = model.InitTask(result.Platform, relayInfo)
		}
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = relay.BuildTaskBillingContext(relayInfo)
		task.Quota = result.Quota
		if result.PendingReconcile && relayInfo.MediaBilling != nil {
			task.Progress = "100%"
			task.Status = model.TaskStatusUnknown
		}
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if result.InitialStatus != "" {
			task.Status = result.InitialStatus
		}
		task.RequestBodyAvailable = requestBodyStored || common.GetContextKeyBool(c, constant.ContextKeyVideoTaskRequestBodyStored)
		task.Properties.RequestID = c.GetString(common.RequestIdKey)
		if relayInfo.TaskRelayInfo != nil && relayInfo.RequestMetrics.HasData() {
			metrics := relayInfo.RequestMetrics
			task.Properties.RequestMetrics = &metrics
		}
		if common.GetContextKeyBool(c, constant.ContextKeyVideoTaskExternalSnapshots) {
			if common.GetContextKeyBool(c, constant.ContextKeyVideoTaskOriginalCaptured) {
				task.Properties.SnapshotKinds = append(task.Properties.SnapshotKinds, "original")
			}
			if common.GetContextKeyBool(c, constant.ContextKeyVideoTaskUpstreamCaptured) {
				task.Properties.SnapshotKinds = append(task.Properties.SnapshotKinds, "upstream")
			}
		}
		if evidence, ok := common.GetContextKeyType[model.TaskRequestEvidence](c, constant.ContextKeyVideoTaskRequestEvidence); ok {
			task.Properties.RequestEvidence = &evidence
		}

		var persistErr error
		if result.PreInsertedTask != nil {
			_, persistErr = task.UpdateWithStatus(model.TaskStatusNotStart)
		} else {
			persistErr = task.Insert()
		}
		if persistErr != nil {
			common.SysError(fmt.Sprintf("persist task error (task_id=%s upstream_id=%s user_id=%d channel_id=%d quota=%d request_id=%s): %s",
				task.TaskID, task.PrivateData.UpstreamTaskID, task.UserId, task.ChannelId, task.Quota, task.Properties.RequestID, persistErr.Error()))
			if taskErr == nil && result.WriteResponse != nil {
				taskErr = &taskdto.TaskError{
					Code:       "task_persist_failed",
					Message:    "task accepted upstream but failed to persist locally; query or contact support with task_id",
					Data:       map[string]any{"task_id": task.TaskID},
					StatusCode: http.StatusInternalServerError,
					SkipRetry:  true,
					Error:      persistErr,
				}
			}
		} else {
			if key := c.GetString("agent_video_receipt"); key != "" {
				if e := model.DB.Model(&model.AgentSubmission{}).Where("key_hash = ?", key).Update("task_id", task.TaskID).Error; e != nil {
					common.SysError("agent video receipt: " + e.Error())
				}
				c.Set("agent_relay_success", taskErr == nil)
			}
			if taskErr == nil && result.WriteResponse != nil {
				result.WriteResponse()
			}
		}
	}

	if taskErr != nil {
		if (result == nil || !result.PendingReconcile) && relayInfo.PublicTaskID != "" && taskErr.StatusCode >= http.StatusBadRequest && taskErr.StatusCode < http.StatusInternalServerError && taskErr.StatusCode != http.StatusRequestTimeout && taskErr.StatusCode != http.StatusTooManyRequests {
			storageService.ScheduleTaskCleanup(relayInfo.PublicTaskID, common.GetTimestamp())
		}
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *taskdto.TaskError, retryTimes int) bool {
	if taskErr == nil || taskErr.SkipRetry {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
