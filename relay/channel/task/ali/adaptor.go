package ali

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

// ============================
// Request / Response structures
// ============================

// AliVideoRequest 阿里通义万相视频生成请求
type AliVideoRequest struct {
	Model      string              `json:"model"`
	Input      AliVideoInput       `json:"input"`
	Parameters *AliVideoParameters `json:"parameters,omitempty"`
}

// AliVideoMedia describes Wan2.7 image-to-video media inputs.
type AliVideoMedia struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// AliVideoInput 视频输入参数
type AliVideoInput struct {
	Prompt         string          `json:"prompt,omitempty"`          // 文本提示词
	ImgURL         string          `json:"img_url,omitempty"`         // 首帧图像URL或Base64（图生视频）
	FirstFrameURL  string          `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string          `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	AudioURL       string          `json:"audio_url,omitempty"`       // 音频URL（wan2.5支持）
	Media          []AliVideoMedia `json:"media,omitempty"`           // 媒体列表（wan2.7-i2v新协议）
	NegativePrompt string          `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string          `json:"template,omitempty"`        // 视频特效模板
}

// AliVideoParameters 视频参数
type AliVideoParameters struct {
	Resolution   string `json:"resolution,omitempty"`    // 分辨率: 480P/720P/1080P（图生视频、首尾帧生视频）
	Size         string `json:"size,omitempty"`          // 尺寸: 如 "832*480"（文生视频）
	Duration     int    `json:"duration,omitempty"`      // 时长: 3-10秒
	PromptExtend bool   `json:"prompt_extend,omitempty"` // 是否开启prompt智能改写
	Watermark    bool   `json:"watermark,omitempty"`     // 是否添加水印
	Audio        *bool  `json:"audio,omitempty"`         // 是否添加音频（wan2.5）
	Seed         int    `json:"seed,omitempty"`          // 随机数种子
}

// AliVideoResponse 阿里通义万相响应
type AliVideoResponse struct {
	Output    AliVideoOutput `json:"output"`
	RequestID string         `json:"request_id"`
	Code      string         `json:"code,omitempty"`
	Message   string         `json:"message,omitempty"`
	Usage     *AliUsage      `json:"usage,omitempty"`
}

// AliVideoOutput 输出信息
type AliVideoOutput struct {
	ID                string `json:"id,omitempty"`
	WatermarkVideoURL string `json:"watermark_video_url,omitempty"`

	TaskID        string `json:"task_id"`
	TaskStatus    string `json:"task_status"`
	SubmitTime    string `json:"submit_time,omitempty"`
	ScheduledTime string `json:"scheduled_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	OrigPrompt    string `json:"orig_prompt,omitempty"`
	ActualPrompt  string `json:"actual_prompt,omitempty"`
	VideoURL      string `json:"video_url,omitempty"`
	LastFrameURL  string `json:"last_frame_url,omitempty"`
	OutputFormat  string `json:"output_format,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

// aliFlexFloat decodes JSON numbers or quoted numeric strings without truncating fractional seconds.
type aliFlexFloat struct {
	Value   float64
	Present bool
}

func (f *aliFlexFloat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	s := string(trimmed)
	if trimmed[0] == '"' {
		if err := common.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	f.Value = v
	f.Present = true
	return nil
}

// AliUsage 使用统计
type AliUsage struct {
	ServedModel         string          `json:"served_model,omitempty"`
	Model               string          `json:"model,omitempty"`
	Audio               *bool           `json:"audio,omitempty"`
	DynamicRange        string          `json:"dynamic_range,omitempty"`
	Duration            aliFlexFloat    `json:"duration,omitempty"`
	OutputVideoDuration aliFlexFloat    `json:"output_video_duration,omitempty"`
	InputVideoDuration  aliFlexFloat    `json:"input_video_duration,omitempty"`
	VideoCount          dto.IntValue    `json:"video_count,omitempty"`
	SR                  dto.IntValue    `json:"SR,omitempty"`
	Resolution          string          `json:"resolution,omitempty"`
	Size                string          `json:"size,omitempty"`
	FPS                 json.RawMessage `json:"fps,omitempty"`
	Ratio               json.RawMessage `json:"ratio,omitempty"`
}

type AliMetadata struct {
	// Input 相关
	AudioURL       string          `json:"audio_url,omitempty"`       // 音频URL
	ImgURL         string          `json:"img_url,omitempty"`         // 图片URL（图生视频）
	FirstFrameURL  string          `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string          `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	Media          []AliVideoMedia `json:"media,omitempty"`           // 媒体列表（wan2.7-i2v新协议）
	NegativePrompt string          `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string          `json:"template,omitempty"`        // 视频特效模板

	// Parameters 相关
	Resolution   *string `json:"resolution,omitempty"`    // 分辨率: 480P/720P/1080P
	Size         *string `json:"size,omitempty"`          // 尺寸: 如 "832*480"
	Duration     *int    `json:"duration,omitempty"`      // 时长
	PromptExtend *bool   `json:"prompt_extend,omitempty"` // 是否开启prompt智能改写
	Watermark    *bool   `json:"watermark,omitempty"`     // 是否添加水印
	Audio        *bool   `json:"audio,omitempty"`         // 是否添加音频
	Seed         *int    `json:"seed,omitempty"`          // 随机数种子
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType        int
	apiKey             string
	baseURL            string
	kling              *klingRequest
	draftSeconds       float64
	wan3Request        *wan3VideoRequest
	wan3Parsed         *wan3common.ParsedRequest
	ossResourceResolve bool
}

var _ channel.VideoPerSecondBillingAdaptor = (*TaskAdaptor)(nil)

func isAliWan3ProtocolModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	return strings.HasPrefix(lower, "wan3.0") || strings.HasPrefix(lower, "happywan")
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
	a.kling = nil
	a.wan3Request = nil
	a.wan3Parsed = nil
	a.ossResourceResolve = false
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *taskdto.TaskError) {
	a.wan3Request = nil
	a.wan3Parsed = nil
	a.ossResourceResolve = false
	if err := a.tryKling(c, info); err != nil || a.kling != nil {
		return err
	}
	var req relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	// Resolve aliases on a copy: the task pipeline applies model mapping later.
	mappedInfo := *info
	channelMeta := *info.ChannelMeta
	mappedInfo.ChannelMeta = &channelMeta
	mappedInfo.OriginModelName = req.Model
	mappedInfo.UpstreamModelName = req.Model
	if err := helper.ModelMappedHelper(c, &mappedInfo, nil); err != nil {
		return service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}
	allowAutoDuration := info.MediaPricing != nil || billing_setting.GetBillingMode(mappedInfo.OriginModelName) == billing_setting.BillingModeVideoPerSecond
	if !isAliWan3ProtocolModel(mappedInfo.UpstreamModelName) && !allowAutoDuration {
		return relaycommon.ValidateMultipartDirect(c, info)
	}
	parsed, parseErr := wan3common.ParseRequestWithOptions(c, info, wan3common.ParseOptions{
		AllowAutoDuration: allowAutoDuration,
	})
	if parseErr != nil {
		return parseErr
	}
	if !wan3common.IsWan30Model(parsed.UpstreamModel) {
		if tier, _, _, ok := billing_setting.InferResolutionFromModelName(parsed.OriginModel); ok {
			if (parsed.Resolution != "" && parsed.Resolution != tier) || (parsed.SizeResolution != "" && parsed.SizeResolution != tier) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("resolution conflicts with model tier %s", tier), "resolution_tier_mismatch", http.StatusBadRequest)
			}
			parsed.Resolution = tier
		}
	}
	aliReq := BuildWan3Request(parsed)
	if strings.TrimSpace(aliReq.Input.Prompt) == "" && len(aliReq.Input.Media) == 0 {
		return service.TaskErrorWrapperLocal(fmt.Errorf("prompt or media is required"), "invalid_request", http.StatusBadRequest)
	}
	info.Action = constant.TaskActionTextGenerate
	if len(aliReq.Input.Media) > 0 {
		info.Action = constant.TaskActionGenerate
	}
	a.wan3Request = aliReq
	a.wan3Parsed = parsed
	c.Set("task_request", parsed.TaskReq)
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return strings.TrimRight(a.baseURL, "/") + VideoSynthesisPath, nil
}

const VideoSynthesisPath = constant.DashScopeVideoPath

// BuildRequestHeader sets required headers for Ali API
func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DashScope-Async", "enable") // 阿里异步任务必须设置
	if a.ossResourceResolve || hasAliWan3OSSResource(a.wan3Request) {
		req.Header.Set("X-DashScope-OssResourceResolve", "enable")
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	a.ossResourceResolve = false
	var aliReq any = a.wan3Request
	if a.kling != nil {
		aliReq = a.kling
	} else if a.wan3Request == nil {
		taskReq, err := relaycommon.GetTaskRequest(c)
		if err != nil {
			return nil, errors.Wrap(err, "get_task_request_failed")
		}
		aliReq, err = a.convertToAliRequest(info, taskReq)
		if err != nil {
			return nil, errors.Wrap(err, "convert_to_ali_request_failed")
		}
	}
	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		return nil, errors.Wrap(err, "marshal_ali_request_failed")
	}
	bodyBytes, snapshot, err := stageAliMedia(c, info, bodyBytes, a.wan3Request != nil || a.kling != nil)
	if err != nil {
		return nil, err
	}
	a.ossResourceResolve = hasAliOSSResource(bodyBytes)
	if err = relaycommon.RecordVideoTaskUpstreamRequestBody(c, snapshot); err != nil {
		return nil, err
	}
	return bytes.NewReader(bodyBytes), nil
}

func sizeToResolution(size string) (string, error) {
	return wan3common.SizeToResolution(size)
}

func ProcessAliOtherRatios(aliReq *AliVideoRequest) (map[string]float64, error) {
	otherRatios := make(map[string]float64)
	aliRatios := map[string]map[string]float64{
		"wan2.6-i2v": {
			"720P":  1,
			"1080P": 1 / 0.6,
		},
		"wan2.5-t2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-t2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.5-i2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-i2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.2-kf2v-flash": {
			"480P":  1,
			"720P":  2,
			"1080P": 4.8,
		},
		"wan2.2-i2v-flash": {
			"480P": 1,
			"720P": 2,
		},
		"wan2.2-s2v": {
			"480P": 1,
			"720P": 0.9 / 0.5,
		},
	}
	var resolution string

	// size match
	if aliReq.Parameters.Size != "" {
		toResolution, err := sizeToResolution(aliReq.Parameters.Size)
		if err != nil {
			return nil, err
		}
		resolution = toResolution
	} else {
		resolution = strings.ToUpper(aliReq.Parameters.Resolution)
		if !strings.HasSuffix(resolution, "P") {
			resolution = resolution + "P"
		}
	}
	if otherRatio, ok := aliRatios[aliReq.Model]; ok {
		if ratio, ok := otherRatio[resolution]; ok {
			otherRatios[fmt.Sprintf("resolution-%s", resolution)] = ratio
		}
	}
	return otherRatios, nil
}

func isWan27I2VModel(model string) bool {
	return strings.HasPrefix(model, "wan2.7-i2v")
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstTaskImage(req relaycommon.TaskSubmitReq) string {
	if image := strings.TrimSpace(req.Image); image != "" {
		return image
	}
	for _, image := range req.Images {
		if trimmed := strings.TrimSpace(image); trimmed != "" {
			return trimmed
		}
	}
	if inputReference := strings.TrimSpace(req.InputReference); inputReference != "" {
		return inputReference
	}
	return ""
}

func secondTaskImage(req relaycommon.TaskSubmitReq) string {
	nonEmptyImages := 0
	for _, image := range req.Images {
		trimmed := strings.TrimSpace(image)
		if trimmed == "" {
			continue
		}
		nonEmptyImages++
		if nonEmptyImages == 2 {
			return trimmed
		}
	}
	return ""
}

func normalizeWan27I2VInput(aliReq *AliVideoRequest, req relaycommon.TaskSubmitReq) error {
	if !isWan27I2VModel(aliReq.Model) {
		return nil
	}

	if len(aliReq.Input.Media) == 0 {
		firstFrameURL := firstNonEmpty(aliReq.Input.FirstFrameURL, aliReq.Input.ImgURL, firstTaskImage(req))
		lastFrameURL := firstNonEmpty(aliReq.Input.LastFrameURL, secondTaskImage(req))
		audioURL := aliReq.Input.AudioURL

		if firstFrameURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{
				Type: "first_frame",
				URL:  firstFrameURL,
			})
		}
		if lastFrameURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{
				Type: "last_frame",
				URL:  lastFrameURL,
			})
		}
		if audioURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{
				Type: "driving_audio",
				URL:  audioURL,
			})
		}
	}

	if len(aliReq.Input.Media) == 0 {
		return fmt.Errorf("wan2.7-i2v requires image, images, input_reference, or input.media")
	}

	// Wan2.7 image-to-video uses the new input.media protocol. Avoid sending
	// legacy fields that belong to wan2.6 and earlier image-to-video APIs.
	aliReq.Input.ImgURL = ""
	aliReq.Input.FirstFrameURL = ""
	aliReq.Input.LastFrameURL = ""
	aliReq.Input.AudioURL = ""
	return nil
}

func (a *TaskAdaptor) convertToAliRequest(info *relaycommon.RelayInfo, req relaycommon.TaskSubmitReq) (*AliVideoRequest, error) {
	upstreamModel := req.Model
	if info.IsModelMapped {
		upstreamModel = info.UpstreamModelName
	}
	aliReq := &AliVideoRequest{
		Model: upstreamModel,
		Input: AliVideoInput{
			Prompt: req.Prompt,
			ImgURL: firstTaskImage(req),
		},
		Parameters: &AliVideoParameters{
			PromptExtend: true, // 默认开启智能改写
			Watermark:    false,
		},
	}

	// 处理分辨率映射
	if req.Size != "" {
		// text to video size must be contained *
		if strings.Contains(req.Model, "t2v") && !strings.Contains(req.Size, "*") {
			return nil, fmt.Errorf("invalid size: %s, example: %s", req.Size, "1920*1080")
		}
		if strings.Contains(req.Size, "*") {
			aliReq.Parameters.Size = req.Size
		} else {
			resolution := strings.ToUpper(req.Size)
			// 支持 480p, 720p, 1080p 或 480P, 720P, 1080P
			if !strings.HasSuffix(resolution, "P") {
				resolution = resolution + "P"
			}
			aliReq.Parameters.Resolution = resolution
		}
	} else {
		// 根据模型设置默认分辨率
		if strings.Contains(req.Model, "t2v") { // image to video
			if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Size = "1920*1080"
			} else if strings.HasPrefix(req.Model, "wan2.2") {
				aliReq.Parameters.Size = "1920*1080"
			} else {
				aliReq.Parameters.Size = "1280*720"
			}
		} else {
			if strings.HasPrefix(req.Model, "wan2.6") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-flash") {
				aliReq.Parameters.Resolution = "720P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-plus") {
				aliReq.Parameters.Resolution = "1080P"
			} else {
				aliReq.Parameters.Resolution = "720P"
			}
		}
	}

	// 处理时长
	if req.Duration > 0 {
		aliReq.Parameters.Duration = req.Duration
	} else if req.Seconds != "" {
		seconds, err := strconv.Atoi(req.Seconds)
		if err != nil {
			return nil, errors.Wrap(err, "convert seconds to int failed")
		} else {
			aliReq.Parameters.Duration = seconds
		}
	}
	if aliReq.Parameters.Duration <= 0 {
		aliReq.Parameters.Duration = 5 // 默认5秒
	}

	// 从 metadata 中提取额外参数
	if req.Metadata != nil {
		if metadataBytes, err := common.Marshal(req.Metadata); err == nil {
			err = common.Unmarshal(metadataBytes, aliReq)
			if err != nil {
				return nil, errors.Wrap(err, "unmarshal metadata failed")
			}
		} else {
			return nil, errors.Wrap(err, "marshal metadata failed")
		}
	}

	if aliReq.Model != upstreamModel {
		return nil, errors.New("can't change model with metadata")
	}

	if err := normalizeWan27I2VInput(aliReq, req); err != nil {
		return nil, err
	}

	return aliReq, nil
}

// EstimateBilling 根据用户请求参数计算 OtherRatios（时长、分辨率等）。
// 在 ValidateRequestAndSetAction 之后、价格计算之前调用。
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.wan3Request != nil && a.wan3Request.Parameters != nil && a.wan3Request.Parameters.Duration != nil {
		dur := *a.wan3Request.Parameters.Duration
		if dur > 0 {
			return map[string]float64{"seconds": float64(dur)}
		}
		return map[string]float64{"seconds": float64(wan3common.MaxOutputSeconds(a.wan3Request.Model))}
	}
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}

	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return nil
	}

	// metadata can override Duration past standard request validation;
	// cap it because it is used as a billing multiplier.
	otherRatios := map[string]float64{
		"seconds": float64(min(aliReq.Parameters.Duration, relaycommon.MaxTaskDurationSeconds)),
	}
	ratios, err := ProcessAliOtherRatios(aliReq)
	if err != nil {
		return otherRatios
	}
	for k, v := range ratios {
		otherRatios[k] = v
	}
	return otherRatios
}

func (a *TaskAdaptor) EstimateVideoPerSecondBilling(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	snapshot *billing_setting.VideoPricingSnapshot,
) (*relaycommon.VideoPerSecondEstimate, *taskdto.TaskError) {
	if a.wan3Request == nil || a.wan3Parsed == nil || a.wan3Request.Parameters == nil {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second billing requires a parsed DashScope video request"),
			"unsupported_video_billing_model",
			http.StatusBadRequest,
		)
	}
	sentResolution, ok := billing_setting.NormalizeVideoResolution(a.wan3Request.Parameters.Resolution)
	if !ok {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("invalid sent resolution %q for video_per_second billing", a.wan3Request.Parameters.Resolution),
			"invalid_resolution",
			http.StatusBadRequest,
		)
	}
	if a.wan3Parsed.DynamicRange == "hdr" {
		sentResolution = "4K HDR"
	}
	if _, rateOK := snapshot.RateForResolution(sentResolution); info.MediaPricing == nil && !rateOK {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second pricing is not configured for model %q at resolution %s", snapshot.ModelName, sentResolution),
			"video_pricing_resolution_not_configured",
			http.StatusBadRequest,
		)
	}

	maxSeconds := float64(wan3common.MaxOutputSeconds(a.wan3Parsed.UpstreamModel))
	est := &relaycommon.VideoPerSecondEstimate{
		SentResolution:      sentResolution,
		InputDurationSource: "none",
	}
	if a.wan3Parsed.IsAutoDuration() {
		est.OutputAutoDuration = true
		est.PreConsumeOutputSeconds = maxSeconds
	} else {
		dur := float64(a.wan3Parsed.EffectiveDuration())
		est.RequestedOutputSeconds = dur
		est.PreConsumeOutputSeconds = dur
	}

	inputVideos := a.wan3Parsed.InputVideoItems()
	if len(inputVideos) == 0 {
		return est, nil
	}
	est.HasInputVideo = true
	est.InputVideoCount = len(inputVideos)
	for i, item := range inputVideos {
		if strings.TrimSpace(item.URL) == "" {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("input video media[%d] URL is empty", i),
				"invalid_input_video",
				http.StatusBadRequest,
			)
		}
	}

	if info.MediaPricing != nil && info.MediaPricing.Mode != billing_setting.MediaIO || info.MediaPricing == nil && !snapshot.HasPositiveInputVideoRate() {
		est.InputDurationSource = "input_price_zero"
		return est, nil
	}

	var (
		probedTotal     float64
		preConsumeTotal float64
		hasProbed       bool
		hasOSS          bool
	)
	for i, item := range inputVideos {
		trimmedURL := strings.TrimSpace(item.URL)
		if strings.HasPrefix(strings.ToLower(trimmedURL), "oss://") {
			hasOSS = true
			preConsumeTotal += maxSeconds
			continue
		}
		probeInfo, err := service.ProbeVideoURL(c.Request.Context(), trimmedURL, service.VideoProbeOptions{})
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("failed to inspect input reference video[%d] duration: %w", i, err),
				"invalid_input_video",
				http.StatusBadRequest,
			)
		}
		hasProbed = true
		probedTotal += probeInfo.DurationSeconds
		preConsumeTotal += probeInfo.DurationSeconds
	}
	if !wan3common.IsWan30Model(a.wan3Parsed.UpstreamModel) && probedTotal > maxSeconds {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("reference videos exceed %.0f seconds", maxSeconds), "input_video_duration_exceeded", http.StatusBadRequest)
	}
	if preConsumeTotal > float64(relaycommon.MaxTaskDurationSeconds) {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("total input reference video duration %.2fs exceeds maximum allowed %ds", preConsumeTotal, relaycommon.MaxTaskDurationSeconds),
			"input_video_duration_exceeded",
			http.StatusBadRequest,
		)
	}
	if hasOSS && !wan3common.IsWan30Model(a.wan3Parsed.UpstreamModel) {
		preConsumeTotal = min(preConsumeTotal, maxSeconds)
	}
	est.ProbedInputVideoSeconds = probedTotal
	est.PreConsumeInputSeconds = preConsumeTotal
	switch {
	case hasProbed && hasOSS:
		est.InputDurationSource = "mixed_probe_and_oss_reserve"
	case hasOSS:
		est.InputDurationSource = "oss_conservative_reserve"
	default:
		est.InputDurationSource = "probed_input_media"
	}
	return est, nil
}

// DoRequest delegates to common helper
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

// DoResponse handles upstream response
func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *taskdto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	// 解析阿里响应
	var aliResp AliVideoResponse
	if err := common.Unmarshal(responseBody, &aliResp); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	// 检查错误
	if aliResp.Code != "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("%s: %s", aliResp.Code, aliResp.Message), "ali_api_error", resp.StatusCode)
		return
	}

	if aliResp.Output.TaskID == "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
		return
	}

	// 转换为 OpenAI 格式响应
	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = info.PublicTaskID
	openAIResp.TaskID = info.PublicTaskID
	openAIResp.Model = c.GetString("model")
	if openAIResp.Model == "" && info != nil {
		openAIResp.Model = info.OriginModelName
	}
	openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	openAIResp.CreatedAt = common.GetTimestamp()

	// 返回 OpenAI 格式
	c.JSON(http.StatusOK, openAIResp)

	return aliResp.Output.TaskID, responseBody, nil
}

// FetchTask 查询任务状态
func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}

	if shared, _ := body["dashscope"].(bool); shared {
		realtime, _ := body["realtime"].(bool)
		return FetchDashScopeTask(baseUrl, key, taskID, proxy, realtime)
	}
	uri := fmt.Sprintf("%s/api/v1/tasks/%s", baseUrl, taskID)

	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

// ParseTaskResult 解析任务结果
func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var aliResp AliVideoResponse
	if err := common.Unmarshal(respBody, &aliResp); err != nil {
		return nil, errors.Wrap(err, "unmarshal task result failed")
	}

	taskResult := relaycommon.TaskInfo{
		TaskID: aliResp.Output.TaskID,
		Code:   0,
	}

	// 状态映射
	switch aliResp.Output.TaskStatus {
	case "PENDING":
		taskResult.Status = model.TaskStatusQueued
	case "RUNNING":
		taskResult.Status = model.TaskStatusInProgress
	case "SUCCEEDED":
		taskResult.Status = model.TaskStatusSuccess
		// 阿里直接返回视频URL，不需要额外的代理端点
		taskResult.Url = aliResp.Output.VideoURL
		taskResult.VideoUsage = extractAliVideoUsage(&aliResp)
	case "FAILED", "CANCELED", "UNKNOWN":
		if aliResp.Output.TaskStatus == "UNKNOWN" {
			taskResult.TaskID = ""
		}
		taskResult.Status = model.TaskStatusFailure
		if aliResp.Message != "" {
			taskResult.Reason = aliResp.Message
		} else if aliResp.Output.Message != "" {
			taskResult.Reason = fmt.Sprintf("task failed, code: %s , message: %s", aliResp.Output.Code, aliResp.Output.Message)
		} else {
			taskResult.Reason = "task failed"
		}
	default:
		taskResult.Status = model.TaskStatusQueued
	}

	return &taskResult, nil
}

func (a *TaskAdaptor) VideoQueryUsage(task *model.Task) *dto.VideoTaskUsage {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return nil
	}
	var resp AliVideoResponse
	if common.Unmarshal(task.Data, &resp) != nil {
		return nil
	}
	return PublicVideoUsage(&resp)
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	var aliResp AliVideoResponse
	if err := common.Unmarshal(task.Data, &aliResp); err != nil {
		return nil, errors.Wrap(err, "unmarshal ali response failed")
	}

	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = task.TaskID
	openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	openAIResp.Model = task.Properties.OriginModelName
	openAIResp.SetProgressStr(task.Progress)
	openAIResp.CreatedAt = task.CreatedAt
	openAIResp.CompletedAt = task.UpdatedAt

	// 设置视频URL（核心字段）
	openAIResp.SetMetadata("url", aliResp.Output.VideoURL)
	if task.PrivateData.Draft != nil {
		openAIResp.SetMetadata("draft_id", task.TaskID)
	}
	if aliResp.Output.WatermarkVideoURL != "" {
		openAIResp.SetMetadata("watermark_video_url", aliResp.Output.WatermarkVideoURL)
	}
	if usage := PublicVideoUsage(&aliResp); usage != nil {
		openAIResp.SetDurationSeconds(usage.OutputVideoDuration)
		if task.UsesDashScopeVideo() {
			openAIResp.SetMetadata("usage", usage)
			if frame := aliResp.Output.LastFrameURL; wan3common.ValidLastFrameURL(frame) {
				openAIResp.SetMetadata("last_frame_url", frame)
			}
		}
	}

	// 错误处理
	if aliResp.Code != "" {
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    aliResp.Code,
			Message: aliResp.Message,
		}
	} else if aliResp.Output.Code != "" {
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    aliResp.Output.Code,
			Message: aliResp.Output.Message,
		}
	}

	return common.Marshal(openAIResp)
}

// PublicVideoUsage preserves the provider's total and component durations separately.
func PublicVideoUsage(resp *AliVideoResponse) *dto.VideoTaskUsage {
	if resp.Output.TaskStatus != "SUCCEEDED" {
		return nil
	}
	var usage dto.VideoTaskUsage
	raw := resp.Usage
	if raw == nil {
		return &usage
	}
	if raw.DynamicRange == "sdr" || raw.DynamicRange == "hdr" {
		usage.DynamicRange = raw.DynamicRange
	}
	if raw.Duration.Present && raw.Duration.Value > 0 && raw.Duration.Value <= 2*relaycommon.MaxTaskDurationSeconds {
		usage.Duration = &raw.Duration.Value
	}
	if raw.InputVideoDuration.Present && raw.InputVideoDuration.Value >= 0 && raw.InputVideoDuration.Value <= relaycommon.MaxTaskDurationSeconds {
		usage.InputVideoDuration = &raw.InputVideoDuration.Value
	}
	if raw.OutputVideoDuration.Present && raw.OutputVideoDuration.Value > 0 && raw.OutputVideoDuration.Value <= relaycommon.MaxTaskDurationSeconds {
		usage.OutputVideoDuration = &raw.OutputVideoDuration.Value
	} else if !raw.OutputVideoDuration.Present && usage.InputVideoDuration != nil && usage.Duration != nil {
		if seconds := *usage.Duration - *usage.InputVideoDuration; seconds > 0 && seconds <= relaycommon.MaxTaskDurationSeconds {
			usage.OutputVideoDuration = &seconds
		}
	}
	if raw.VideoCount > 0 {
		usage.VideoCount = lo.ToPtr(int(raw.VideoCount))
	}
	if media := extractAliVideoUsage(resp); media != nil {
		if sr := billing_setting.VideoSR(media.Resolution); sr > 0 {
			usage.SR = &sr
		}
	}
	var fps dto.IntValue
	if len(raw.FPS) != 0 && common.Unmarshal(raw.FPS, &fps) == nil && fps > 0 && fps <= 240 {
		usage.FPS = lo.ToPtr(int(fps))
	}
	var ratio string
	if len(raw.Ratio) != 0 && common.Unmarshal(raw.Ratio, &ratio) == nil {
		if wan3common.ValidOutputRatio(ratio) {
			usage.Ratio = lo.ToPtr(strings.TrimSpace(ratio))
		}
	}
	return &usage
}

func extractAliVideoUsage(resp *AliVideoResponse) *relaycommon.TaskVideoUsage {
	if resp == nil {
		return nil
	}
	vu := &relaycommon.TaskVideoUsage{
		RawOutputURL: strings.TrimSpace(resp.Output.VideoURL),
	}
	if resp.Usage != nil {
		u := resp.Usage
		vu.ServedModel = firstNonEmpty(u.ServedModel, u.Model)
		vu.Audio = u.Audio
		if u.DynamicRange == "hdr" || u.DynamicRange == "sdr" {
			vu.HDR = common.GetPointer(u.DynamicRange == "hdr")
		}
		if u.Duration.Present {
			vu.BilledSeconds = u.Duration.Value
		}
		invalidTotal := u.Duration.Present && !(u.Duration.Value > 0 && u.Duration.Value <= 2*relaycommon.MaxTaskDurationSeconds)
		invalidOutput := u.OutputVideoDuration.Present && !(u.OutputVideoDuration.Value > 0 && u.OutputVideoDuration.Value <= relaycommon.MaxTaskDurationSeconds)
		invalidInput := u.InputVideoDuration.Present && !(u.InputVideoDuration.Value >= 0 && u.InputVideoDuration.Value <= relaycommon.MaxTaskDurationSeconds)
		vu.Unverified = u.VideoCount < 0 || u.VideoCount > 1 || invalidTotal || invalidOutput || invalidInput
		if u.OutputVideoDuration.Present && u.OutputVideoDuration.Value > 0 {
			vu.OutputVideoSeconds = u.OutputVideoDuration.Value
			vu.HasOutputDuration = true
		} else if !u.OutputVideoDuration.Present && u.Duration.Present && u.Duration.Value > 0 {
			// DashScope duration may include the input reference video.
			seconds := u.Duration.Value
			if u.InputVideoDuration.Present {
				seconds -= u.InputVideoDuration.Value
			}
			if seconds > 0 && u.InputVideoDuration.Value >= 0 && seconds <= relaycommon.MaxTaskDurationSeconds {
				vu.DerivedOutput = true
				vu.OutputVideoSeconds = seconds
				vu.HasOutputDuration = true
			}
		}
		if u.InputVideoDuration.Present && u.InputVideoDuration.Value >= 0 {
			vu.InputVideoSeconds = u.InputVideoDuration.Value
			vu.HasInputDuration = true
		}
		if res, ok := billing_setting.NormalizeVideoResolution(u.Resolution); ok {
			vu.Resolution = res
		} else if res, ok := billing_setting.NormalizeVideoResolution(u.Size); ok {
			vu.Resolution = res
		} else if int(u.SR) > 0 {
			if res, ok := billing_setting.NormalizeVideoResolution(strconv.Itoa(int(u.SR))); ok {
				vu.Resolution = res
			}
		}
	}
	if u := resp.Usage; u != nil {
		if resp.Output.ID != "" && vu.Resolution == "480P" {
			vu.Draft = &relaycommon.VideoDraft{ID: resp.Output.ID}
		}
		if u.SR != 0 && billing_setting.VideoSR(vu.Resolution) != int(u.SR) {
			vu.Unverified = true
		}
		if u.DynamicRange != "" && vu.HDR == nil || u.DynamicRange == "hdr" && vu.Resolution != "4K" {
			vu.Unverified = true
		}
		if vu.Resolution != "4K" && u.DynamicRange == "" {
			vu.HDR = common.GetPointer(false)
		}
	}
	if !vu.HasOutputDuration && !vu.HasInputDuration && vu.Resolution == "" && vu.RawOutputURL == "" {
		return nil
	}
	return vu
}

func convertAliStatus(aliStatus string) string {
	switch aliStatus {
	case "PENDING":
		return dto.VideoStatusQueued
	case "RUNNING":
		return dto.VideoStatusInProgress
	case "SUCCEEDED":
		return dto.VideoStatusCompleted
	case "FAILED", "CANCELED", "UNKNOWN":
		return dto.VideoStatusFailed
	default:
		return dto.VideoStatusUnknown
	}
}

// Wan3 uses separate request types so legacy Wan serialization stays unchanged.
type wan3VideoRequest struct {
	Model      string               `json:"model"`
	Input      AliVideoInput        `json:"input"`
	Parameters *wan3VideoParameters `json:"parameters"`
}

type wan3VideoParameters struct {
	DynamicRange      string         `json:"dynamic_range,omitempty"`
	Resolution        string         `json:"resolution,omitempty"`
	Size              string         `json:"size,omitempty"`
	Ratio             string         `json:"ratio,omitempty"`
	Duration          *int           `json:"duration,omitempty"`
	Audio             *dto.BoolValue `json:"audio,omitempty"`
	PromptExtend      *dto.BoolValue `json:"prompt_extend,omitempty"`
	Watermark         *dto.BoolValue `json:"watermark,omitempty"`
	Seed              *int           `json:"seed,omitempty"`
	ReferenceTaskType string         `json:"reference_task_type,omitempty"`
	OutputFormat      string         `json:"output_format,omitempty"`
	ReturnLastFrame   *dto.BoolValue `json:"return_last_frame,omitempty"`
}

// BuildWan3Request is shared by native and compatible DashScope video channels.
func BuildWan3Request(parsed *wan3common.ParsedRequest) *wan3VideoRequest {
	duration := parsed.EffectiveDuration()
	resolution := "720P"
	if parsed.Resolution != "" {
		resolution = parsed.Resolution
	} else if parsed.SizeResolution != "" {
		resolution = parsed.SizeResolution
	}
	ratio := parsed.Ratio
	if ratio == "" {
		ratio = parsed.SizeRatio
	}
	promptExtend := parsed.PromptExtend
	seed := parsed.Seed
	if wan3common.IsHappyWanModel(parsed.UpstreamModel) {
		promptExtend = nil
		seed = nil
	} else if promptExtend == nil && wan3common.IsWan30Model(parsed.UpstreamModel) {
		promptExtend = lo.ToPtr(dto.BoolValue(true))
	}

	var media []AliVideoMedia
	if len(parsed.Media) > 0 {
		media = make([]AliVideoMedia, len(parsed.Media))
		for i, item := range parsed.Media {
			media[i] = AliVideoMedia{
				Type: strings.TrimSpace(item.Type),
				URL:  strings.TrimSpace(item.URL),
			}
		}
	}

	return &wan3VideoRequest{
		Model: parsed.UpstreamModel,
		Input: AliVideoInput{
			Prompt:         parsed.Prompt,
			Media:          media,
			NegativePrompt: parsed.NegativePrompt,
			Template:       parsed.Template,
		},
		Parameters: &wan3VideoParameters{
			Resolution:        resolution,
			Ratio:             ratio,
			Duration:          &duration,
			Audio:             parsed.Audio,
			PromptExtend:      promptExtend,
			Watermark:         parsed.Watermark,
			Seed:              seed,
			ReferenceTaskType: parsed.ReferenceTaskType,
			OutputFormat:      parsed.OutputFormat,
			DynamicRange:      parsed.DynamicRange,
			ReturnLastFrame:   parsed.ReturnLastFrame,
		},
	}
}
