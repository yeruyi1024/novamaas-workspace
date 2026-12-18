package bgwhcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
	proxy       string
	originModel string
	jobRequest  *JobRequest
	happyWan    *wan3common.ParsedRequest
}

type stagedRequestBody struct {
	inputBody      []byte
	body           []byte
	convertedCount int
}

type stagingError struct {
	statusCode int
	code       string
	err        error
}

func (e *stagingError) Error() string {
	if e == nil || e.err == nil {
		return "base64 staging failed"
	}
	return e.err.Error()
}

func (e *stagingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (e *stagingError) HTTPStatusCode() int {
	if e == nil || e.statusCode == 0 {
		return http.StatusInternalServerError
	}
	return e.statusCode
}

func (e *stagingError) ErrorCode() string {
	if e == nil || e.code == "" {
		return "base64_staging_failed"
	}
	return e.code
}

func (e *stagingError) ShouldSkipRetry() bool { return true }

var (
	_ channel.TaskAdaptor                  = (*TaskAdaptor)(nil)
	_ channel.OpenAIVideoConverter         = (*TaskAdaptor)(nil)
	_ channel.TaskSubmitLifecycle          = (*TaskAdaptor)(nil)
	_ channel.TaskDataSanitizer            = (*TaskAdaptor)(nil)
	_ channel.VideoPerSecondBillingAdaptor = (*TaskAdaptor)(nil)
)

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.jobRequest = nil
	a.happyWan = nil
	a.originModel = ""
	if info == nil {
		a.baseURL = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
		return
	}
	a.ChannelType = info.ChannelType
	baseURL := strings.TrimSpace(info.ChannelBaseUrl)
	if baseURL == "" {
		baseURL = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
	}
	a.baseURL = strings.TrimRight(baseURL, "/")
	a.apiKey = strings.TrimSpace(info.ApiKey)
	if info.ChannelMeta != nil {
		a.proxy = strings.TrimSpace(info.ChannelSetting.Proxy)
	}
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	a.jobRequest = nil
	a.happyWan = nil
	a.originModel = ""
	badReq := func(code, msg string) *taskdto.TaskError {
		return service.TaskErrorWrapperLocal(errors.New(msg), code, http.StatusBadRequest)
	}

	if info != nil && info.Action == constant.TaskActionRemix {
		return badReq("unsupported_action", "video remix is not supported by BGWHCM")
	}
	if c.Request != nil && strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data") {
		return badReq("unsupported_input", "multipart file upload is not supported by BGWHCM; use application/json with public media URLs or staged Base64 media")
	}

	parsed, parseErr := wan3common.ParseRequestWithOptions(c, info, wan3common.ParseOptions{
		AllowAutoDuration: true,
	})
	if parseErr != nil {
		return parseErr
	}

	happyWan := wan3common.IsHappyWanModel(parsed.UpstreamModel)
	originTier, originWan := ResolutionTierForModel(parsed.OriginModel)
	upstreamTier, upstreamWan := ResolutionTierForModel(parsed.UpstreamModel)
	_, originPrime := wan3PrimeResolutionTier(parsed.OriginModel)
	upstreamPrimeTier, upstreamPrime := wan3PrimeResolutionTier(parsed.UpstreamModel)
	aliasTier, _, _, hasAliasTier := billing_setting.InferResolutionFromModelName(parsed.OriginModel)

	if originPrime && !upstreamPrime {
		return badReq("invalid_model_mapping", "Wan3.0 Prime must map to a Wan3.0 Prime model on BGWHCM")
	}

	var jobModel, tierResolution string
	switch {
	case happyWan:
		if originWan {
			return badReq("invalid_model_mapping", "Wan3.0 model cannot be mapped to HappyWan on BGWHCM")
		}
		jobModel = parsed.UpstreamModel
		tierResolution = wan3common.FirstNonEmpty(aliasTier, parsed.Resolution, parsed.SizeResolution, "480P")
	case upstreamPrime:
		if originWan || wan3common.IsHappyWanModel(parsed.OriginModel) {
			return badReq("invalid_model_mapping", "Wan3.0 or HappyWan cannot be mapped to Wan3.0 Prime on BGWHCM")
		}
		if upstreamPrimeTier != "" && hasAliasTier && aliasTier != upstreamPrimeTier {
			return badReq("invalid_model_mapping", fmt.Sprintf("model mapping cannot change resolution tier from %s to %s", aliasTier, upstreamPrimeTier))
		}
		// BGWHCM accepts the base Prime name and a separate resolution.
		jobModel = wan3PrimeModel
		tierResolution = wan3common.FirstNonEmpty(aliasTier, upstreamPrimeTier, parsed.Resolution, parsed.SizeResolution, "1080P")
	case originWan || upstreamWan:
		if strings.Contains(strings.ToLower(parsed.OriginModel), "prime") || strings.Contains(strings.ToLower(parsed.UpstreamModel), "prime") {
			return badReq("unsupported_model", fmt.Sprintf("model %q is not supported by BGWHCM", parsed.OriginModel))
		}
		if wan3common.IsHappyWanModel(parsed.OriginModel) || strings.HasPrefix(strings.ToLower(parsed.UpstreamModel), "happywan") {
			return badReq("invalid_model_mapping", "unsupported mapping between HappyWan and Wan3.0 on BGWHCM")
		}
		if upstreamWan && hasAliasTier && aliasTier != upstreamTier {
			return badReq("invalid_model_mapping", fmt.Sprintf("model mapping cannot change resolution tier from %s to %s", aliasTier, upstreamTier))
		}
		// Older Wan3.0 channels can map tiered public models to unqualified upstream names.
		tierResolution = wan3common.FirstNonEmpty(originTier, upstreamTier)
	default:
		models, _ := common.GetContextKeyType[[]string](c, constant.ContextKeyChannelModels)
		if !lo.ContainsBy(models, func(modelName string) bool {
			return strings.TrimSpace(modelName) == parsed.OriginModel
		}) {
			return badReq("unsupported_model", fmt.Sprintf("model %q is not supported by this BGWHCM channel; add it to the channel models", parsed.OriginModel))
		}
		jobModel = strings.TrimSpace(parsed.UpstreamModel)
		if jobModel == "" {
			return badReq("invalid_model_mapping", "BGWHCM upstream model name is empty")
		}
		mappedTier, _, _, _ := billing_setting.InferResolutionFromModelName(jobModel)
		if hasAliasTier && mappedTier != "" && aliasTier != mappedTier {
			return badReq("invalid_model_mapping", fmt.Sprintf("model mapping cannot change resolution tier from %s to %s", aliasTier, mappedTier))
		}
		tierResolution = wan3common.FirstNonEmpty(aliasTier, mappedTier, parsed.Resolution, parsed.SizeResolution, "480P")
	}
	// Legacy portal requests without an explicit model always use Wan 3.0.
	if jobModel == "" && parsed.EffectiveDuration() > wan3common.MaxWan30Seconds {
		return badReq("invalid_request", "Wan 3.0 duration must be between 2 and 30 seconds")
	}
	if parsed.Copies != nil && *parsed.Copies != 1 {
		return badReq("invalid_copies", "BGWHCM only supports single video generation (copies/n must be 1)")
	}
	if parsed.Watermark != nil && !happyWan {
		return badReq("unsupported_parameter", "parameter watermark is not supported by BGWHCM")
	}
	if strings.TrimSpace(parsed.NegativePrompt) != "" {
		return badReq("unsupported_parameter", "input.negative_prompt is not supported by BGWHCM")
	}
	if strings.TrimSpace(parsed.Template) != "" {
		return badReq("unsupported_parameter", "input.template is not supported by BGWHCM")
	}
	if parsed.Resolution != "" && parsed.Resolution != tierResolution {
		return badReq("resolution_tier_mismatch", fmt.Sprintf("parameters.resolution %s conflicts with model %s (requires %s)", parsed.Resolution, parsed.OriginModel, tierResolution))
	}
	if parsed.SizeResolution != "" && parsed.SizeResolution != tierResolution {
		return badReq("resolution_tier_mismatch", fmt.Sprintf("size %s (%s) conflicts with model %s (requires %s)", parsed.SizeRaw, parsed.SizeResolution, parsed.OriginModel, tierResolution))
	}
	maxPrompt := MaxPromptRunes
	if happyWan {
		maxPrompt = 25000
	}
	if utf8.RuneCountInString(parsed.Prompt) > maxPrompt {
		return badReq("invalid_prompt", fmt.Sprintf("prompt exceeds maximum length of %d characters", maxPrompt))
	}
	if !parsed.HasExplicitMedia && parsed.LegacyImageCount > 2 {
		return badReq("invalid_media", "legacy images array supports at most 2 frames (first/last); use input.media with type reference_image for multiple reference images")
	}
	if aliasErr := applyBGWHCMFrameImageAliases(parsed); aliasErr != nil {
		return badReq("invalid_media", aliasErr.Error())
	}

	originModel := parsed.OriginModel
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" {
		originModel = strings.TrimSpace(info.OriginModelName)
	}
	if parsed.IsAutoDuration() && billing_setting.GetBillingMode(originModel) != billing_setting.BillingModeVideoPerSecond {
		maxDuration := wan3common.MaxOutputSeconds(parsed.UpstreamModel)
		return badReq("invalid_request", fmt.Sprintf("duration must be between 2 and %d seconds unless video_per_second pricing is configured for automatic duration", maxDuration))
	}
	allowBase64Staging := isBase64StagingEnabled(info, originModel)
	bgwhcmMedia, action, mediaErr := buildBGWHCMMedia(parsed.Media, allowBase64Staging, happyWan)
	if mediaErr != nil {
		return badReq("invalid_media", mediaErr.Error())
	}
	if parsed.PromptExtend != nil && !happyWan {
		hasDocument := lo.ContainsBy(bgwhcmMedia, func(item Media) bool {
			return item.Kind == "file" || item.Kind == "link"
		})
		if !hasDocument {
			return badReq("unsupported_parameter", "parameter prompt_extend is not supported by BGWHCM outside file or link mode")
		}
		if !bool(*parsed.PromptExtend) {
			return badReq("invalid_request", "file and link inputs require prompt_extend=true")
		}
	}
	promptText := parsed.Prompt
	if strings.TrimSpace(promptText) == "" {
		promptText = ""
	}
	if promptText == "" && len(bgwhcmMedia) == 0 {
		return badReq("invalid_request", "prompt or media is required")
	}

	finalRatio := wan3common.FirstNonEmpty(parsed.Ratio, parsed.SizeRatio, "adaptive")
	var audioPtr *bool
	if parsed.Audio != nil {
		audioPtr = lo.ToPtr(bool(*parsed.Audio))
	}

	seed := parsed.Seed
	if happyWan {
		seed = nil
		parsed.Resolution, parsed.Ratio = tierResolution, finalRatio
		a.happyWan = parsed
	}
	a.originModel = originModel
	a.jobRequest = &JobRequest{
		Model:      jobModel,
		Prompt:     promptText,
		Copies:     1,
		Resolution: tierResolution,
		Ratio:      finalRatio,
		Duration:   parsed.EffectiveDuration(),
		Audio:      audioPtr,
		Seed:       seed,
		Moderation: lo.ToPtr(true),
		Media:      bgwhcmMedia,
	}
	info.Action = action
	c.Set("task_request", parsed.TaskReq)
	return nil
}

func isBase64StagingEnabled(info *relaycommon.RelayInfo, modelName string) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	if info.ChannelOtherSettings.Base64Staging == nil {
		return info.ChannelType == constant.ChannelTypeBGWHCM
	}
	return info.ChannelOtherSettings.IsBase64StagingEnabled(modelName)
}

func applyBGWHCMFrameImageAliases(parsed *wan3common.ParsedRequest) error {
	firstAlias, hasFirstAlias, err := parseRequiredTopLevelString(parsed.TopLevel, "first_frame_image")
	if err != nil {
		return err
	}
	lastAlias, hasLastAlias, err := parseRequiredTopLevelString(parsed.TopLevel, "last_frame_image")
	if err != nil {
		return err
	}
	if !hasFirstAlias && !hasLastAlias {
		return nil
	}
	// Explicit input.media takes priority over top-level compatibility aliases,
	// preventing duplicate or conflicting frame entries.
	if parsed.HasExplicitMedia {
		return nil
	}

	var existingFirst, existingLast string
	for _, item := range parsed.Media {
		switch strings.TrimSpace(item.Type) {
		case "first_frame":
			existingFirst = strings.TrimSpace(item.URL)
		case "last_frame":
			existingLast = strings.TrimSpace(item.URL)
		}
	}
	if hasFirstAlias && existingFirst != "" {
		return fmt.Errorf("conflicting first-frame inputs: first_frame_image cannot be combined with image, images, input_reference, input.first_frame_url, or input.img_url")
	}
	if hasLastAlias && existingLast != "" {
		return fmt.Errorf("conflicting last-frame inputs: last_frame_image cannot be combined with images or input.last_frame_url")
	}

	rebuilt := make([]wan3common.MediaItem, 0, len(parsed.Media)+2)
	if firstURL := wan3common.FirstNonEmpty(existingFirst, firstAlias); firstURL != "" {
		rebuilt = append(rebuilt, wan3common.MediaItem{Type: "first_frame", URL: firstURL})
	}
	if lastURL := wan3common.FirstNonEmpty(existingLast, lastAlias); lastURL != "" {
		rebuilt = append(rebuilt, wan3common.MediaItem{Type: "last_frame", URL: lastURL})
	}
	for _, item := range parsed.Media {
		switch strings.TrimSpace(item.Type) {
		case "first_frame", "last_frame":
			continue
		default:
			rebuilt = append(rebuilt, item)
		}
	}
	parsed.Media = rebuilt
	return nil
}

func parseRequiredTopLevelString(topLevel map[string]json.RawMessage, key string) (string, bool, error) {
	raw, exists := topLevel[key]
	if !exists {
		return "", false, nil
	}
	trimmedRaw := bytes.TrimSpace(raw)
	if len(trimmedRaw) == 0 || bytes.Equal(trimmedRaw, []byte("null")) {
		return "", true, fmt.Errorf("%s must be a non-empty string", key)
	}
	var value string
	if err := common.Unmarshal(trimmedRaw, &value); err != nil {
		return "", true, fmt.Errorf("%s must be a string", key)
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", true, fmt.Errorf("%s must not be empty", key)
	}
	return trimmed, true, nil
}

func buildBGWHCMMedia(items []wan3common.MediaItem, allowBase64Staging, happyWan bool) ([]Media, string, error) {
	if len(items) == 0 {
		return nil, constant.TaskActionTextGenerate, nil
	}
	maxTotal := MaxTotalMedia
	maxImages, maxVideos, maxAudios := MaxReferenceImages, MaxReferenceVideos, MaxReferenceAudios
	if happyWan {
		maxTotal = maxHappyWanTotalMedia
		maxImages, maxVideos, maxAudios = maxHappyWanReferenceImages, maxHappyWanReferenceVideos, maxHappyWanReferenceAudios
	}
	if len(items) > maxTotal {
		return nil, "", fmt.Errorf("too many media items (%d); maximum allowed is %d", len(items), maxTotal)
	}
	result := make([]Media, 0, len(items))
	var firstCount, lastCount, refImageCount, refAudioCount, refVideoCount int
	documentKind := ""
	for _, item := range items {
		mediaType, mediaURL := strings.TrimSpace(item.Type), strings.TrimSpace(item.URL)
		switch mediaType {
		case "first_frame", "last_frame", "reference_image":
			if IsDataURI(mediaURL) {
				if !allowBase64Staging {
					return nil, "", fmt.Errorf("%s: base64/data URI media input requires enabling Base64 staging for this channel/model, or provide a public http(s) URL", mediaType)
				}
				if err := validateBase64MediaDataURI(mediaURL, "image"); err != nil {
					return nil, "", fmt.Errorf("%s: %w", mediaType, err)
				}
			} else if err := ValidatePublicMediaURL(mediaURL); err != nil {
				return nil, "", fmt.Errorf("%s: %w", mediaType, err)
			}
			role := "ref"
			if mediaType == "first_frame" {
				role = "first"
				firstCount++
			} else if mediaType == "last_frame" {
				role = "last"
				lastCount++
			} else {
				refImageCount++
			}
			result = append(result, Media{Kind: "image", Role: role, URL: mediaURL})
		case "reference_audio", "reference_video":
			kind := "audio"
			if mediaType == "reference_video" {
				kind = "video"
				refVideoCount++
			} else {
				refAudioCount++
			}
			if IsDataURI(mediaURL) && allowBase64Staging {
				if err := validateBase64MediaDataURI(mediaURL, kind); err != nil {
					return nil, "", fmt.Errorf("%s: %w", mediaType, err)
				}
			} else if err := ValidatePublicMediaURL(mediaURL); err != nil {
				return nil, "", fmt.Errorf("%s: %w", mediaType, err)
			}
			result = append(result, Media{Kind: kind, URL: mediaURL})
		case "file", "link":
			if happyWan {
				return nil, "", fmt.Errorf("%s media is not supported by BGWHCM HappyWan", mediaType)
			}
			if documentKind != "" {
				return nil, "", fmt.Errorf("file and link are mutually exclusive and only one file or link is allowed")
			}
			if err := ValidatePublicMediaURL(mediaURL); err != nil {
				return nil, "", fmt.Errorf("%s: %w", mediaType, err)
			}
			documentKind = mediaType
			result = append(result, Media{Kind: mediaType, URL: mediaURL})
		case "":
			return nil, "", fmt.Errorf("media item type is required")
		default:
			return nil, "", fmt.Errorf("unsupported media type %q", mediaType)
		}
	}
	switch {
	case firstCount > 1:
		return nil, "", fmt.Errorf("at most one first_frame is allowed")
	case lastCount > 1:
		return nil, "", fmt.Errorf("at most one last_frame is allowed")
	case lastCount > 0 && firstCount == 0 && !happyWan:
		return nil, "", fmt.Errorf("last_frame requires first_frame")
	case (firstCount > 0 || lastCount > 0) && (refImageCount > 0 || refAudioCount > 0 || refVideoCount > 0 || documentKind != ""):
		return nil, "", fmt.Errorf("first_frame/last_frame cannot be combined with reference_image, reference_audio, reference_video, file, or link")
	case refImageCount > maxImages:
		return nil, "", fmt.Errorf("at most %d reference_image items are allowed", maxImages)
	case refAudioCount > maxAudios:
		return nil, "", fmt.Errorf("at most %d reference_audio items are allowed", maxAudios)
	case refVideoCount > maxVideos:
		return nil, "", fmt.Errorf("at most %d reference_video items are allowed", maxVideos)
	case refImageCount > 0 || refAudioCount > 0 || refVideoCount > 0 || documentKind != "":
		return result, constant.TaskActionReferenceGenerate, nil
	case firstCount > 0 && lastCount > 0:
		return result, constant.TaskActionFirstTailGenerate, nil
	default:
		return result, constant.TaskActionGenerate, nil
	}
}

func (a *TaskAdaptor) EstimateBilling(_ *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.jobRequest == nil || a.jobRequest.Duration <= 0 {
		return nil
	}
	return map[string]float64{"seconds": float64(a.jobRequest.Duration)}
}

func (a *TaskAdaptor) EstimateVideoPerSecondBilling(
	c *gin.Context,
	_ *relaycommon.RelayInfo,
	snapshot *billing_setting.VideoPricingSnapshot,
) (*relaycommon.VideoPerSecondEstimate, *taskdto.TaskError) {
	if a.jobRequest == nil {
		return nil, service.TaskErrorWrapperLocal(
			errors.New("BGWHCM request not validated"),
			"invalid_request",
			http.StatusBadRequest,
		)
	}
	sentResolution, ok := billing_setting.NormalizeVideoResolution(a.jobRequest.Resolution)
	if !ok {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("invalid BGWHCM resolution %q", a.jobRequest.Resolution),
			"invalid_resolution",
			http.StatusBadRequest,
		)
	}
	if a.happyWan != nil && a.happyWan.DynamicRange == "hdr" {
		sentResolution = "4K HDR"
	}
	if _, rateOK := snapshot.RateForResolution(sentResolution); !rateOK {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second pricing is not configured for model %q at resolution %s", snapshot.ModelName, sentResolution),
			"video_pricing_resolution_not_configured",
			http.StatusBadRequest,
		)
	}
	happyWan := wan3common.IsHappyWanModel(a.jobRequest.Model)
	maxOutput := float64(wan3common.MaxOutputSeconds(a.jobRequest.Model))
	if a.jobRequest.Model == "" {
		maxOutput = wan3common.MaxWan30Seconds
	}
	maxRefVideo := float64(MaxReferenceVideoSeconds)
	if happyWan {
		maxRefVideo = maxOutput
	}
	estimate := &relaycommon.VideoPerSecondEstimate{
		SentResolution: sentResolution, InputDurationSource: "none",
	}
	if a.jobRequest.Duration == -1 {
		estimate.OutputAutoDuration = true
		estimate.PreConsumeOutputSeconds = maxOutput
	} else {
		estimate.RequestedOutputSeconds = float64(a.jobRequest.Duration)
		estimate.PreConsumeOutputSeconds = estimate.RequestedOutputSeconds
	}
	chargeInput := snapshot.HasPositiveInputVideoRate()
	for i, item := range a.jobRequest.Media {
		if item.Kind != "video" {
			continue
		}
		estimate.HasInputVideo = true
		estimate.InputVideoCount++
		if !chargeInput {
			estimate.InputDurationSource = "input_price_zero"
			continue
		}
		probe, err := service.ProbeVideoURL(c.Request.Context(), item.URL, service.VideoProbeOptions{})
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("could not determine duration for reference video at media[%d]", i),
				"invalid_input_video", http.StatusBadRequest,
			)
		}
		estimate.ProbedInputVideoSeconds += probe.DurationSeconds
		estimate.InputDurationSource = "probed_input_media"
	}
	if estimate.ProbedInputVideoSeconds > maxRefVideo {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("BGWHCM reference video total must not exceed %.0f seconds", maxRefVideo),
			"input_video_duration_exceeded", http.StatusBadRequest,
		)
	}
	if !happyWan {
		if estimate.ProbedInputVideoSeconds+estimate.RequestedOutputSeconds > maxOutput {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("BGWHCM Wan3.0 reference video plus output must not exceed %.0f seconds", maxOutput),
				"input_video_duration_exceeded", http.StatusBadRequest,
			)
		}
		if estimate.OutputAutoDuration {
			estimate.PreConsumeOutputSeconds = maxOutput - estimate.ProbedInputVideoSeconds
		}
	}
	estimate.PreConsumeInputSeconds = estimate.ProbedInputVideoSeconds
	return estimate, nil
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if baseURL == "" {
		baseURL = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
	}
	if a.happyWan != nil {
		return baseURL + ali.VideoSynthesisPath, nil
	}
	return baseURL + "/api/portal/jobs", nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	if a.happyWan != nil {
		req.Header.Set("X-DashScope-Async", "enable")
	}
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.jobRequest == nil {
		return nil, fmt.Errorf("BGWHCM request not validated")
	}
	if info == nil || strings.TrimSpace(info.PublicTaskID) == "" {
		return nil, fmt.Errorf("public task ID is required")
	}
	payload := *a.jobRequest
	payload.ID = info.PublicTaskID
	payload.Copies = 1
	bodyBytes, err := common.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal BGWHCM request failed: %w", err)
	}

	if hasDataURIMedia(payload.Media) {
		originModel := wan3common.FirstNonEmpty(info.OriginModelName, a.originModel)
		if !isBase64StagingEnabled(info, originModel) {
			return nil, &stagingError{
				statusCode: http.StatusBadRequest,
				code:       "base64_staging_disabled",
				err:        errors.New("base64/data URI media input requires enabling Base64 staging for this channel/model"),
			}
		}
		policyKey := model.StoragePolicyRelayMediaTemp
		if info.ChannelOtherSettings.Base64Staging != nil {
			if configured := strings.TrimSpace(info.ChannelOtherSettings.Base64Staging.StoragePolicy); configured != "" {
				policyKey = configured
			}
		}
		cacheKey := "bgwhcm_base64_staging:" + policyKey
		if cached, exists := c.Get(cacheKey); exists {
			if staged, ok := cached.(stagedRequestBody); ok && bytes.Equal(staged.inputBody, bodyBytes) {
				bodyBytes = staged.body
				common.SetContextKey(c, constant.ContextKeyTemporaryMediaConvertedCount, staged.convertedCount)
				common.SetContextKey(c, constant.ContextKeyTemporaryMediaConverted, staged.convertedCount > 0)
			} else {
				bodyBytes, err = a.materializeAndCacheBase64(c, info, bodyBytes, policyKey, cacheKey)
				if err != nil {
					return nil, err
				}
			}
		} else {
			bodyBytes, err = a.materializeAndCacheBase64(c, info, bodyBytes, policyKey, cacheKey)
			if err != nil {
				return nil, err
			}
		}
	}

	if err = validateOutboundBGWHCMMedia(bodyBytes); err != nil {
		return nil, err
	}
	if a.happyWan != nil {
		req := ali.BuildWan3Request(a.happyWan)
		// Keep the channel's existing staging policy and only use the
		// materialized media URLs in the DashScope payload.
		for i := range req.Input.Media {
			req.Input.Media[i].URL = gjson.GetBytes(bodyBytes, fmt.Sprintf("media.%d.url", i)).String()
		}
		bodyBytes, err = common.Marshal(req)
		if err != nil {
			return nil, err
		}
	}
	snapshotBytes := sanitizeBGWHCMRequestSnapshot(bodyBytes)
	if err = relaycommon.RecordVideoTaskUpstreamRequestBody(c, snapshotBytes); err != nil {
		return nil, err
	}
	return bytes.NewReader(bodyBytes), nil
}

func (a *TaskAdaptor) materializeAndCacheBase64(c *gin.Context, info *relaycommon.RelayInfo, bodyBytes []byte, policyKey string, cacheKey string) ([]byte, error) {
	inputCopy := append([]byte(nil), bodyBytes...)
	materialized, convertedCount, err := taskcommon.MaterializeVideoTaskBase64(
		c,
		bodyBytes,
		info,
		policyKey,
		storageService.Base64StagingSourceBGWHCM,
	)
	if err != nil {
		statusCode := http.StatusInternalServerError
		var statusErr interface{ HTTPStatusCode() int }
		if errors.As(err, &statusErr) {
			statusCode = statusErr.HTTPStatusCode()
		}
		return nil, &stagingError{
			statusCode: statusCode,
			code:       "base64_staging_failed",
			err:        err,
		}
	}
	c.Set(cacheKey, stagedRequestBody{
		inputBody:      inputCopy,
		body:           materialized,
		convertedCount: convertedCount,
	})
	common.SetContextKey(c, constant.ContextKeyTemporaryMediaConvertedCount, convertedCount)
	common.SetContextKey(c, constant.ContextKeyTemporaryMediaConverted, convertedCount > 0)
	return materialized, nil
}

func hasDataURIMedia(items []Media) bool {
	for _, item := range items {
		if IsDataURI(item.URL) {
			return true
		}
	}
	return false
}

func validateOutboundBGWHCMMedia(bodyBytes []byte) error {
	media := gjson.GetBytes(bodyBytes, "media")
	if !media.Exists() || media.Type == gjson.Null {
		return nil
	}
	if !media.IsArray() {
		return &stagingError{statusCode: http.StatusInternalServerError, code: "invalid_outbound_media", err: errors.New("outbound media must be an array")}
	}
	for index, item := range media.Array() {
		rawURL := strings.TrimSpace(item.Get("url").String())
		if err := ValidatePublicMediaURL(rawURL); err != nil {
			return &stagingError{
				statusCode: http.StatusBadGateway,
				code:       "invalid_outbound_media",
				err:        fmt.Errorf("outbound media[%d]: %w", index, err),
			}
		}
	}
	return nil
}

func sanitizeBGWHCMRequestSnapshot(bodyBytes []byte) []byte {
	mediaPath := "media"
	if gjson.GetBytes(bodyBytes, "input.media").IsArray() {
		mediaPath = "input.media"
	}
	media := gjson.GetBytes(bodyBytes, mediaPath)
	if !media.IsArray() {
		return bodyBytes
	}
	sanitized := append([]byte(nil), bodyBytes...)
	for index, item := range media.Array() {
		rawURL := item.Get("url").String()
		if rawURL == "" {
			continue
		}
		masked := relaycommon.SanitizeURLForLog(rawURL)
		if masked == rawURL {
			continue
		}
		if updated, err := sjson.SetBytes(sanitized, fmt.Sprintf("%s.%d.url", mediaPath, index), masked); err == nil {
			sanitized = updated
		}
	}
	return sanitized
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *taskdto.TaskError) {
	taskID, taskData, _, pendingReconcile, taskErr := a.HandleSubmitResult(c, resp, nil, info)
	if taskErr != nil {
		return "", nil, taskErr
	}
	if pendingReconcile {
		return "", nil, a.submitUnknownError(info.PublicTaskID, http.StatusBadGateway)
	}
	a.WriteSubmitResponse(c, info, taskData)
	return taskID, taskData, nil
}

func (a *TaskAdaptor) HandleSubmitResult(
	c *gin.Context,
	resp *http.Response,
	reqErr error,
	info *relaycommon.RelayInfo,
) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
	publicID := ""
	if info != nil {
		publicID = info.PublicTaskID
	}
	if a.happyWan != nil {
		return handleHappyWanSubmit(resp, reqErr, publicID)
	}
	pendingOutcome := func(statusCode int) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
		b, _ := common.Marshal(SanitizedTaskData{ID: publicID, Status: "submitted", ReconcilePending: true})
		return publicID, b, model.TaskStatusSubmitted, true, a.submitUnknownError(publicID, statusCode)
	}

	if reqErr != nil || resp == nil {
		if data, status, ok := a.probeJobAfterUncertainSubmit(publicID, false); ok {
			return publicID, data, status, false, nil
		}
		var netErr net.Error
		if errors.Is(reqErr, context.DeadlineExceeded) || (errors.As(reqErr, &netErr) && netErr.Timeout()) {
			return pendingOutcome(http.StatusGatewayTimeout)
		}
		return pendingOutcome(http.StatusBadGateway)
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	_ = resp.Body.Close()
	if readErr != nil || int64(len(body)) > MaxResponseBodyBytes {
		if data, status, ok := a.probeJobAfterUncertainSubmit(publicID, false); ok {
			return publicID, data, status, false, nil
		}
		return pendingOutcome(http.StatusBadGateway)
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted:
		var job JobResponse
		valid := len(bytes.TrimSpace(body)) > 0 && common.Unmarshal(body, &job) == nil &&
			(job.ID != "" || job.JobID != "") &&
			(job.ID == "" || publicID == "" || job.ID == publicID) &&
			len(job.Tasks) <= 1 && !strings.EqualFold(strings.TrimSpace(job.Status), "partial")
		if !valid {
			if data, status, ok := a.probeJobAfterUncertainSubmit(publicID, false); ok {
				return publicID, data, status, false, nil
			}
			return pendingOutcome(http.StatusBadGateway)
		}
		return publicID, SanitizeJobResponse(publicID, body), deriveInitialTaskStatus(&job), false, nil

	case http.StatusConflict:
		if data, status, matched := a.probeJobAfterUncertainSubmit(publicID, true); matched {
			return publicID, data, status, false, nil
		}
		return "", nil, "", false, &taskdto.TaskError{
			Code: "duplicate_task_id", Message: "duplicate task id conflict; please retry with a new request",
			StatusCode: http.StatusConflict, LocalError: true, SkipRetry: true,
			Error: fmt.Errorf("bgwhcm duplicate_id conflict for %s", publicID),
		}

	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		var job JobResponse
		msg := ""
		if common.Unmarshal(body, &job) == nil {
			_, msg = extractErrorCodeAndMessage(job.Error, job.Code, job.Message)
		}
		msg = SanitizeUpstreamError(msg, resp.StatusCode)
		return "", nil, "", false, &taskdto.TaskError{
			Code: "invalid_request", Message: msg, StatusCode: http.StatusBadRequest,
			LocalError: true, SkipRetry: true, Error: errors.New(msg),
		}

	case http.StatusRequestEntityTooLarge:
		msg := SanitizeUpstreamError("", http.StatusRequestEntityTooLarge)
		return "", nil, "", false, &taskdto.TaskError{
			Code: "payload_too_large", Message: msg, StatusCode: http.StatusRequestEntityTooLarge,
			LocalError: true, SkipRetry: true, Error: errors.New(msg),
		}

	case http.StatusUnauthorized, http.StatusForbidden:
		msg := SanitizeUpstreamError("", resp.StatusCode)
		return "", nil, "", false, &taskdto.TaskError{
			Code: "upstream_auth_failed", Message: msg, StatusCode: resp.StatusCode, Error: errors.New(msg),
		}

	case http.StatusPaymentRequired:
		if info != nil {
			logger.LogError(c, fmt.Sprintf("bgwhcm upstream HTTP 402 on channel #%d for task %s", info.ChannelId, publicID))
		}
		msg := SanitizeUpstreamError("", http.StatusPaymentRequired)
		return "", nil, "", false, &taskdto.TaskError{
			Code: "upstream_unavailable", Message: msg, StatusCode: http.StatusServiceUnavailable, Error: errors.New(msg),
		}

	case http.StatusTooManyRequests:
		var partial JobResponse
		if common.Unmarshal(body, &partial) == nil && (partial.JobID != "" || partial.ID == publicID) {
			if data, status, ok := a.probeJobAfterUncertainSubmit(publicID, false); ok {
				return publicID, data, status, false, nil
			}
			return pendingOutcome(http.StatusBadGateway)
		}
		return "", nil, "", false, &taskdto.TaskError{
			Code: "upstream_rate_limited", Message: "upstream rate limit exceeded, please retry later",
			StatusCode: http.StatusTooManyRequests, SkipRetry: true, Error: errors.New("upstream rate limit exceeded"),
		}

	default:
		if data, status, ok := a.probeJobAfterUncertainSubmit(publicID, false); ok {
			return publicID, data, status, false, nil
		}
		logger.LogWarn(c, fmt.Sprintf("bgwhcm submit status unknown for task %s (upstream HTTP %d)", publicID, resp.StatusCode))
		return pendingOutcome(http.StatusBadGateway)
	}
}

func (a *TaskAdaptor) WriteSubmitResponse(c *gin.Context, info *relaycommon.RelayInfo, taskData []byte) {
	openAIResp := dto.NewOpenAIVideo()
	if info != nil {
		openAIResp.ID = info.PublicTaskID
		openAIResp.TaskID = info.PublicTaskID
		openAIResp.Model = info.OriginModelName
	}
	if openAIResp.Model == "" {
		openAIResp.Model = c.GetString("model")
	}
	openAIResp.Status = dto.VideoStatusQueued
	openAIResp.CreatedAt = common.GetTimestamp()

	var sanitized SanitizedTaskData
	if len(taskData) > 0 && common.Unmarshal(taskData, &sanitized) == nil && sanitized.Status == "running" {
		openAIResp.Status = dto.VideoStatusInProgress
		if sanitized.Progress > 0 {
			openAIResp.Progress = clampProgress(sanitized.Progress, false)
		}
	}
	c.JSON(http.StatusOK, openAIResp)
}

func (a *TaskAdaptor) submitUnknownError(publicID string, statusCode int) *taskdto.TaskError {
	return &taskdto.TaskError{
		Code: "submit_status_unknown", Message: "upstream submission status is unknown; query this task_id before resubmitting",
		Data: map[string]any{"task_id": publicID}, StatusCode: statusCode, SkipRetry: true,
		Error: fmt.Errorf("bgwhcm submit status unknown for %s", publicID),
	}
}

func (a *TaskAdaptor) probeJobAfterUncertainSubmit(publicID string, requireStrictMatch bool) ([]byte, model.TaskStatus, bool) {
	resp, err := a.fetchJobWithOptions(a.baseURL, a.apiKey, publicID, a.proxy, requireStrictMatch)
	if err != nil || resp == nil {
		return nil, "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	if err != nil || int64(len(body)) > MaxResponseBodyBytes {
		return nil, "", false
	}
	var job JobResponse
	if common.Unmarshal(body, &job) != nil || job.ID != publicID || len(job.Tasks) > 1 {
		return nil, "", false
	}
	if requireStrictMatch && !a.matchesCurrentRequest(&job) {
		return nil, "", false
	}
	return SanitizeJobResponse(publicID, body), deriveInitialTaskStatus(&job), true
}

func (a *TaskAdaptor) matchesCurrentRequest(job *JobResponse) bool {
	if job == nil || a.jobRequest == nil ||
		strings.TrimSpace(job.Model) != a.jobRequest.Model ||
		(job.Copies > 0 && job.Copies != 1) ||
		(job.Resolution != "" && !strings.EqualFold(strings.TrimSpace(job.Resolution), a.jobRequest.Resolution)) ||
		(job.Duration != 0 && job.Duration != a.jobRequest.Duration) ||
		(job.Ratio != "" && a.jobRequest.Ratio != "" && strings.TrimSpace(job.Ratio) != a.jobRequest.Ratio) ||
		(job.Prompt != "" && job.Prompt != a.jobRequest.Prompt) {
		return false
	}
	if a.jobRequest.Prompt != "" {
		return job.Prompt == a.jobRequest.Prompt
	}
	return strings.EqualFold(strings.TrimSpace(job.Resolution), a.jobRequest.Resolution) && job.Duration == a.jobRequest.Duration
}

func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}
	if id, ok := strings.CutPrefix(taskID, dashScopeTaskPrefix); ok {
		realtime, _ := body["realtime"].(bool)
		return fetchHappyWanVideo(baseUrl, key, id, proxy, realtime)
	}
	return a.fetchJobWithOptions(baseUrl, key, taskID, proxy, false)
}

func (a *TaskAdaptor) fetchJobWithOptions(baseUrl, key, taskID, proxy string, full bool) (*http.Response, error) {
	trimmedID := strings.TrimSpace(taskID)
	if trimmedID == "" || trimmedID != taskID || strings.ContainsAny(trimmedID, "/\\?#@ \t\r\n") || strings.Contains(trimmedID, "..") {
		return nil, fmt.Errorf("invalid task_id path segment")
	}
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseUrl), "/")
	if trimmedBase == "" {
		trimmedBase = constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM]
	}
	uri := fmt.Sprintf("%s/api/portal/jobs/%s", trimmedBase, url.PathEscape(trimmedID))
	if full {
		uri += "?full=1"
	}
	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
	req.Header.Set("Accept", "application/json")
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	if len(bytes.TrimSpace(respBody)) == 0 {
		return nil, fmt.Errorf("empty BGWHCM job response")
	}
	var job JobResponse
	if err := common.Unmarshal(respBody, &job); err != nil {
		return nil, fmt.Errorf("unmarshal BGWHCM job response failed: %w", err)
	}
	topStatus := strings.ToLower(strings.TrimSpace(job.Status))
	if topStatus == "partial" {
		return nil, fmt.Errorf("unexpected partial status in single-clip BGWHCM job")
	}
	if len(job.Tasks) > 1 {
		return nil, fmt.Errorf("expected single BGWHCM task item, got %d", len(job.Tasks))
	}

	result := &relaycommon.TaskInfo{Code: 0, TaskID: strings.TrimSpace(job.ID)}
	if len(job.Tasks) == 0 {
		if (topStatus == "queued" || topStatus == "pending" || topStatus == "submitted") && (job.ID != "" || job.JobID != "") {
			result.Status = model.TaskStatusQueued
			return result, nil
		}
		return nil, fmt.Errorf("BGWHCM job response missing task items (status=%q)", job.Status)
	}

	item := job.Tasks[0]
	itemStatus := strings.ToLower(strings.TrimSpace(item.Status))
	progressPtr := item.Progress
	if progressPtr == nil {
		progressPtr = job.Progress
	}

	switch itemStatus {
	case "queued", "pending":
		result.Status = model.TaskStatusQueued
		if progressPtr != nil {
			result.Progress = fmt.Sprintf("%d%%", clampProgress(*progressPtr, false))
		}
	case "running", "processing", "in_progress":
		result.Status = model.TaskStatusInProgress
		if progressPtr != nil {
			result.Progress = fmt.Sprintf("%d%%", clampProgress(*progressPtr, false))
		}
	case "succeeded", "completed":
		result.Status = model.TaskStatusSuccess
		result.Progress = taskcommon.ProgressComplete
		validURL, hasValidURL := validateVideoResultURL(item.VideoURL)
		downloadPath, hasDownloadPath := ValidateRelativeDownloadPath(item.DownloadURL)
		if !hasValidURL && !hasDownloadPath {
			return nil, fmt.Errorf("BGWHCM task succeeded without a valid video_url or download_url")
		}
		if hasValidURL {
			result.Url = validURL
		}
		vu := &relaycommon.TaskVideoUsage{
			RawOutputURL: validURL,
			DownloadPath: downloadPath,
		}
		if item.InputSeconds != nil && *item.InputSeconds >= 0 && *item.InputSeconds <= relaycommon.MaxTaskDurationSeconds {
			vu.HasInputDuration = true
			vu.InputVideoSeconds = *item.InputSeconds
		}
		if item.Seconds > 0 {
			vu.OutputVideoSeconds = item.Seconds
			vu.HasOutputDuration = true
		}
		if res, ok := billing_setting.NormalizeVideoResolution(job.Resolution); ok {
			vu.Resolution = res
		}
		result.VideoUsage = vu
		return result, nil
	case "failed", "canceled", "cancelled":
		result.Status = model.TaskStatusFailure
		result.Progress = taskcommon.ProgressComplete
		_, msg := extractErrorCodeAndMessage(item.Error, item.ErrorCode, item.Message)
		if msg == "" {
			_, msg = extractErrorCodeAndMessage(job.Error, job.Code, job.Message)
		}
		if msg != "" {
			result.Reason = SanitizeUpstreamError(msg, 0)
		} else if itemStatus == "canceled" || itemStatus == "cancelled" {
			result.Reason = "task canceled"
		} else {
			result.Reason = "task failed"
		}
	default:
		return nil, fmt.Errorf("unknown BGWHCM task status %q", item.Status)
	}
	return result, nil
}

func (a *TaskAdaptor) SanitizeTaskData(publicTaskID string, respBody []byte) []byte {
	return SanitizeJobResponse(publicTaskID, respBody)
}

func (a *TaskAdaptor) VideoQueryUsage(task *model.Task) *dto.VideoTaskUsage {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return nil
	}
	var stored SanitizedTaskData
	_ = common.Unmarshal(task.Data, &stored)
	return publicBGWHCMVideoUsage(task, stored)
}

func publicBGWHCMVideoUsage(task *model.Task, stored SanitizedTaskData) *dto.VideoTaskUsage {
	output, resolution := stored.OutputVideoDuration, stored.Resolution
	input := stored.InputVideoDuration
	if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoBilling != nil {
		v := bc.VideoBilling
		if v.ActualOutputSeconds > 0 && v.ActualOutputSeconds <= relaycommon.MaxTaskDurationSeconds {
			output = v.ActualOutputSeconds
		}
		if normalized, ok := billing_setting.NormalizeVideoResolution(v.ActualResolution); ok {
			resolution = normalized
		}
		if !v.HasInputVideo {
			input = lo.ToPtr(0.0)
		} else if (v.ActualInputSource == "upstream_usage" || v.ActualInputSource == "probed_input_media") &&
			v.ActualInputVideoSeconds > 0 && v.ActualInputVideoSeconds <= relaycommon.MaxTaskDurationSeconds {
			input = &v.ActualInputVideoSeconds
		}
	}
	usage := &dto.VideoTaskUsage{VideoCount: lo.ToPtr(1), InputVideoDuration: input}
	usage.DynamicRange = stored.DynamicRange
	if stored.FPS > 0 {
		usage.FPS = &stored.FPS
	}
	if stored.Ratio != "" {
		usage.Ratio = &stored.Ratio
	}
	if task.PrivateData.OutputFPS > 0 {
		usage.FPS = &task.PrivateData.OutputFPS
	}
	if task.PrivateData.OutputRatio != "" {
		usage.Ratio = &task.PrivateData.OutputRatio
	}
	resolution, _ = billing_setting.NormalizeVideoResolution(resolution)
	if sr := billing_setting.VideoSR(resolution); sr > 0 {
		usage.SR = &sr
	}
	if output > 0 && output <= relaycommon.MaxTaskDurationSeconds {
		usage.OutputVideoDuration = &output
		if input != nil {
			total := decimal.NewFromFloat(output).Add(decimal.NewFromFloat(*input)).InexactFloat64()
			usage.Duration = &total
		}
	}
	return usage
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, fmt.Errorf("task is nil")
	}
	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = task.TaskID
	openAIResp.Status = task.Status.ToVideoStatus()
	openAIResp.Model = wan3common.FirstNonEmpty(task.Properties.OriginModelName, task.Properties.UpstreamModelName)
	openAIResp.SetProgressStr(task.Progress)
	openAIResp.CreatedAt = lo.Ternary(task.CreatedAt > 0, task.CreatedAt, task.SubmitTime)
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		openAIResp.CompletedAt = lo.Ternary(task.FinishTime > 0, task.FinishTime, task.UpdatedAt)
	}

	var sanitized SanitizedTaskData
	if len(task.Data) > 0 {
		_ = common.Unmarshal(task.Data, &sanitized)
	}
	if task.Status == model.TaskStatusSuccess {
		usage := publicBGWHCMVideoUsage(task, sanitized)
		openAIResp.SetDurationSeconds(usage.OutputVideoDuration)
		if sanitized.LastFrameURL != "" {
			openAIResp.SetMetadata("last_frame_url", sanitized.LastFrameURL)
		}
		if task.IsHappyWanVideo() {
			openAIResp.SetMetadata("usage", usage)
		}
		if sanitized.OutputFormat != "" {
			openAIResp.SetMetadata("output_format", sanitized.OutputFormat)
		}
		if resultURL := wan3common.FirstNonEmpty(task.PrivateData.ResultURL, sanitized.VideoURL); resultURL != "" {
			openAIResp.SetMetadata("url", resultURL)
		}
	}
	if task.Status == model.TaskStatusFailure {
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    wan3common.FirstNonEmpty(sanitized.ErrorCode, "task_failed"),
			Message: wan3common.FirstNonEmpty(task.FailReason, sanitized.Error, "task failed"),
		}
	}
	return common.Marshal(openAIResp)
}

func (a *TaskAdaptor) GetModelList() []string { return ModelList }
func (a *TaskAdaptor) GetChannelName() string { return ChannelName }

func deriveInitialTaskStatus(job *JobResponse) model.TaskStatus {
	if job == nil {
		return model.TaskStatusSubmitted
	}
	status := job.Status
	if len(job.Tasks) == 1 && strings.TrimSpace(job.Tasks[0].Status) != "" {
		status = job.Tasks[0].Status
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "processing", "in_progress":
		return model.TaskStatusInProgress
	case "queued", "pending":
		return model.TaskStatusQueued
	default:
		return model.TaskStatusSubmitted
	}
}
