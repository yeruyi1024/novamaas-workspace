package ali

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// NativeAdaptor shares the Wan serializer, media staging and pricing with Ali.
// Its separate task platform pins the protocol even for BGWHCM channels.
type NativeAdaptor struct{ TaskAdaptor }

var _ channel.TaskSubmitLifecycle = (*NativeAdaptor)(nil)

func (a *NativeAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if err := a.tryKling(c, info); err != nil || a.kling != nil {
		return err
	}
	bad := func(reason string) *taskdto.TaskError {
		return service.TaskErrorWrapperLocal(fmt.Errorf("%s", reason), "invalid_request", 400)
	}
	parsed, e := wan3common.ParseRequestWithOptions(c, info, wan3common.ParseOptions{AllowAutoDuration: true})
	if e != nil {
		return e
	}
	happy := wan3common.IsHappyWanModel(parsed.UpstreamModel)
	wan30 := wan3common.IsWan30Model(parsed.UpstreamModel)
	perSecond := info.MediaPricing != nil || billing_setting.GetBillingMode(parsed.OriginModel) == billing_setting.BillingModeVideoPerSecond
	// Distribution already enforces the group and token's model access. For
	// other names require a video tariff, not just any Ali channel capability.
	if !happy && !wan30 && !perSecond {
		return bad("Configure per-second video pricing for this model.")
	}
	if parsed.Copies != nil && *parsed.Copies != 1 {
		return bad("Only one video is allowed per request.")
	}
	if !gjson.ParseBytes(parsed.TopLevel["input"]).IsObject() || (strings.TrimSpace(parsed.Prompt) == "" && len(parsed.Media) == 0) {
		return bad("input.prompt or input.media is required.")
	}
	for k := range parsed.TopLevel {
		switch k {
		case "input", "parameters", "model":
		default:
			return bad("Unsupported top-level field: " + k)
		}
	}
	for k := range gjson.ParseBytes(parsed.TopLevel["input"]).Map() {
		switch k {
		case "prompt", "media", "extend_prompt", "function": // The Python SDK adds the last two.
		default:
			return bad("Unsupported input field: " + k)
		}
	}
	for k := range gjson.ParseBytes(parsed.TopLevel["parameters"]).Map() {
		switch k {
		case "resolution", "duration", "ratio", "audio", "watermark":
		case "reference_task_type", "return_last_frame", "output_format", "dynamic_range":
			if wan30 {
				return bad(k + " is not supported on Wan 3.0.")
			}
		case "seed", "prompt_extend":
			if happy {
				return bad(k + " is not supported on HappyWan.")
			}
		default:
			return bad("Unsupported video parameter: " + k)
		}
	}
	if tier, _, _, ok := billing_setting.InferResolutionFromModelName(parsed.OriginModel); ok {
		if parsed.Resolution != "" && parsed.Resolution != tier {
			return bad("Resolution conflicts with the model tier.")
		}
		parsed.Resolution = tier
	}
	if parsed.Resolution == "" {
		parsed.Resolution = "1080P"
	}
	if happy {
		if parsed.Duration == nil {
			auto := -1
			parsed.Duration = &auto
		}
		if parsed.Ratio == "" {
			parsed.Ratio = "adaptive"
		}
	}
	if parsed.IsAutoDuration() && !perSecond {
		return bad("Automatic duration requires per-second pricing.")
	}
	counts := map[string]int{}
	for _, m := range parsed.Media {
		if strings.TrimSpace(m.URL) == "" {
			return bad("Media URL is required.")
		}
		if info.ChannelType == constant.ChannelTypeBGWHCM && isOSSResourceURI(m.URL) {
			return bad("Use a public media URL for this provider.")
		}
		switch m.Type {
		case "first_frame", "last_frame", "reference_image", "reference_video", "reference_audio":
		case "file", "link":
			if happy || parsed.PromptExtend != nil && !bool(*parsed.PromptExtend) {
				return bad("File and link inputs require Wan 3.0 prompt_extend.")
			}
		default:
			return bad("Invalid media type.")
		}
		counts[m.Type]++
	}
	frames := counts["first_frame"] + counts["last_frame"]
	if counts["first_frame"] > 1 || counts["last_frame"] > 1 || frames > 0 && frames != len(parsed.Media) || counts["file"]+counts["link"] > 1 {
		return bad("Invalid media combination.")
	}
	if !wan30 {
		if counts["reference_image"] > 50 || counts["reference_audio"] > 10 || counts["reference_video"] > 10 {
			return bad("Too many video reference items.")
		}
		if parsed.ReferenceTaskType != "" && parsed.ReferenceTaskType != "auto" && (frames > 0 || len(parsed.Media) == 0) {
			return bad("Text and frame inputs require reference_task_type=auto.")
		}
		if parsed.ReferenceTaskType == "extend" && counts["reference_video"] != len(parsed.Media) {
			return bad("Video extension only accepts reference videos.")
		}
	} else if counts["reference_image"] > 10 || counts["reference_video"] > 5 || counts["reference_audio"] > 5 || len(parsed.Media) > 20 || counts["last_frame"] > counts["first_frame"] {
		return bad("Invalid Wan 3.0 media combination.")
	}
	a.wan3Parsed = parsed
	a.wan3Request = BuildWan3Request(parsed)
	info.Action = constant.TaskActionTextGenerate
	if len(parsed.Media) > 0 {
		info.Action = constant.TaskActionGenerate
	}
	c.Set("task_request", parsed.TaskReq)
	return nil
}

func (a *NativeAdaptor) EstimateVideoPerSecondBilling(c *gin.Context, info *relaycommon.RelayInfo, s *billing_setting.VideoPricingSnapshot) (*relaycommon.VideoPerSecondEstimate, *taskdto.TaskError) {
	est, e := a.TaskAdaptor.EstimateVideoPerSecondBilling(c, info, s)
	if e != nil || !wan3common.IsWan30Model(a.wan3Parsed.UpstreamModel) || !est.HasInputVideo {
		return est, e
	}
	if est.ProbedInputVideoSeconds > 15 || est.ProbedInputVideoSeconds+est.RequestedOutputSeconds > wan3common.MaxWan30Seconds {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("Wan 3.0 allows 15s input and 30s combined"), "invalid_duration", 400)
	}
	if est.OutputAutoDuration && est.InputDurationSource == "probed_input_media" {
		est.PreConsumeOutputSeconds = wan3common.MaxWan30Seconds - est.ProbedInputVideoSeconds
	}
	return est, nil
}

func (a *NativeAdaptor) HandleSubmitResult(c *gin.Context, resp *http.Response, reqErr error, info *relaycommon.RelayInfo) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
	fail := func(status int, code, message string) (string, []byte, model.TaskStatus, bool, *taskdto.TaskError) {
		c.Set("dashscope_error", map[string]string{"code": code, "message": message})
		return "", nil, "", false, &taskdto.TaskError{StatusCode: status, Code: code, Message: message, SkipRetry: true, Error: fmt.Errorf("DashScope video submission failed (%d)", status)}
	}
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if reqErr != nil || resp == nil || resp.Body == nil {
		return fail(502, "InternalError", "Submission status unknown. Do not retry automatically.")
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var reply AliVideoResponse
	if err != nil || len(raw) > limit || common.Unmarshal(raw, &reply) != nil {
		return fail(502, "InternalError", "Invalid upstream response.")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || reply.Code != "" {
		status := resp.StatusCode
		if status < 400 {
			status = 502
		}
		if reply.Code == "" {
			reply.Code = "InternalError"
		}
		if reply.Output.TaskID != "" {
			reply.Message = strings.ReplaceAll(reply.Message, reply.Output.TaskID, info.PublicTaskID)
		}
		if reply.Message == "" {
			reply.Message = "Video submission failed."
		}
		return fail(status, reply.Code, common.MaskSensitiveInfo(reply.Message))
	}
	if !ValidTaskID(reply.Output.TaskID) {
		return fail(502, "InternalError", "Missing task ID.")
	}
	data, _ := common.Marshal(gin.H{"output": gin.H{"task_id": info.PublicTaskID, "task_status": "PENDING"}})
	return reply.Output.TaskID, data, model.TaskStatusQueued, false, nil
}

func (a *NativeAdaptor) WriteSubmitResponse(c *gin.Context, info *relaycommon.RelayInfo, _ []byte) {
	c.JSON(200, gin.H{"request_id": c.GetString(common.RequestIdKey), "output": gin.H{"task_id": info.PublicTaskID, "task_status": "PENDING"}})
}

func (a *NativeAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	realtime, _ := body["realtime"].(bool)
	resp, err := FetchDashScopeTask(base, key, id, proxy, realtime)
	if err == errUnknownTask {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"output":{"task_status":"UNKNOWN"}}`))}, nil
	}
	return resp, err
}

// Do not let a transient UNKNOWN response terminate or refund a job.
func (a *NativeAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	if gjson.GetBytes(body, "output.task_status").String() == "UNKNOWN" {
		return nil, fmt.Errorf("DashScope video task not yet visible")
	}
	return a.TaskAdaptor.ParseTaskResult(body)
}

// Do not pass through arbitrary provider or account fields.
func (a *NativeAdaptor) SanitizeTaskData(publicID string, raw []byte) []byte {
	var v AliVideoResponse
	if common.Unmarshal(raw, &v) != nil {
		return nil
	}
	o := v.Output
	o.TaskID = publicID
	o.ID = ""
	if v.Output.TaskID != "" {
		o.Message = strings.ReplaceAll(o.Message, v.Output.TaskID, publicID)
		v.Message = strings.ReplaceAll(v.Message, v.Output.TaskID, publicID)
	}
	o.Message = common.MaskSensitiveInfo(o.Message)
	if o.TaskStatus != "SUCCEEDED" {
		o.VideoURL = ""
		o.WatermarkVideoURL = ""
		o.LastFrameURL = ""
	}
	data := gin.H{"output": o}
	if v.Code != "" {
		data["code"] = v.Code
		data["message"] = common.MaskSensitiveInfo(v.Message)
	}
	if o.TaskStatus == "SUCCEEDED" {
		if !wan3common.ValidLastFrameURL(o.LastFrameURL) {
			o.LastFrameURL = ""
			data["output"] = o
		}
		if v.Usage != nil {
			usage := make(map[string]any)
			if v.Usage.Audio != nil {
				usage["audio"] = *v.Usage.Audio
			}
			for _, k := range []string{"duration", "size", "input_video_duration", "output_video_duration", "fps", "SR", "video_count", "ratio", "served_model", "output_format", "dynamic_range", "model"} {
				field := gjson.GetBytes(raw, "usage."+k)
				if field.Type == gjson.String || field.Type == gjson.Number {
					usage[k] = field.Value()
				}
			}
			data["usage"] = usage
		}
	}
	b, _ := common.Marshal(data)
	return b
}
