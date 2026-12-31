package ali

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// DashScope Kling 4 reports billable duration. No fields from the direct
// Kuaishou API (in particular unit deductions) participate in this protocol.
type klingRequest struct {
	Model string `json:"model"`
	Input struct {
		DraftID string          `json:"draft_id,omitempty"`
		Prompt  string          `json:"prompt,omitempty"`
		Media   []AliVideoMedia `json:"media,omitempty"`
	} `json:"input"`
	Parameters struct {
		Resolution        string `json:"resolution,omitempty"`
		DynamicRange      string `json:"dynamic_range,omitempty"`
		Mode              string `json:"mode,omitempty"`
		Duration          *int   `json:"duration,omitempty"`
		AspectRatio       string `json:"aspect_ratio,omitempty"`
		Audio             *bool  `json:"audio,omitempty"`
		Watermark         *bool  `json:"watermark,omitempty"`
		KeepOriginalSound *bool  `json:"keep_original_sound,omitempty"`
	} `json:"parameters"`
}

func (a *TaskAdaptor) tryKling(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	a.kling = nil
	a.draftSeconds = 0
	if info.MediaPricing == nil || info.MediaPricing.Mode != b.MediaBilled && info.MediaPricing.Mode != b.MediaOutput {
		return nil
	}
	mapped := *info
	meta := *info.ChannelMeta
	mapped.ChannelMeta = &meta
	mapped.UpstreamModelName = info.OriginModelName
	if err := helper.ModelMappedHelper(c, &mapped, nil); err != nil {
		return service.TaskErrorWrapperLocal(err, "model_mapping_failed", 400)
	}
	if info.MediaPricing.Mode == b.MediaOutput && mapped.UpstreamModelName != constant.DashScopeKling45Preview {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	body, err := storage.Bytes()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	if len(info.ParamOverride) > 0 {
		body, err = relaycommon.ApplyParamOverrideWithRelayInfo(body, &mapped)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_parameter_override", 400)
		}
		info.ParamOverrideAudit = mapped.ParamOverrideAudit
	}
	var req klingRequest
	if c.Request.URL.Path != constant.DashScopeVideoPath && !gjson.GetBytes(body, "input").Exists() {
		var compat struct {
			Model      string          `json:"model"`
			Prompt     string          `json:"prompt"`
			Metadata   json.RawMessage `json:"metadata"`
			Seconds    *json.Number    `json:"seconds"`
			Resolution string          `json:"resolution"`
			DraftID    string          `json:"draft_id"`
		}
		if err := common.UnmarshalStrict(body, &compat); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
		}
		if len(compat.Metadata) != 0 {
			if err := common.UnmarshalStrict(compat.Metadata, &req); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_metadata", 400)
			}
		}
		if compat.Seconds != nil {
			if req.Parameters.Duration != nil {
				return service.TaskErrorWrapperLocal(fmt.Errorf("duplicate duration"), "invalid_request", 400)
			}
			value, err := compat.Seconds.Int64()
			if err != nil || value < 3 || value > constant.Kling45MaxSeconds {
				return service.TaskErrorWrapperLocal(fmt.Errorf("invalid duration"), "invalid_request", 400)
			}
			req.Parameters.Duration = common.GetPointer(int(value))
		}
		if compat.Resolution != "" || compat.DraftID != "" {
			if req.Parameters.Resolution != "" && compat.Resolution != "" || req.Input.DraftID != "" && compat.DraftID != "" {
				return service.TaskErrorWrapperLocal(fmt.Errorf("duplicate resolution or draft_id"), "invalid_request", 400)
			}
			req.Parameters.Resolution = firstNonEmpty(compat.Resolution, req.Parameters.Resolution)
			req.Input.DraftID = firstNonEmpty(compat.DraftID, req.Input.DraftID)
		}
		req.Model = compat.Model
		if compat.Prompt != "" {
			req.Input.Prompt = compat.Prompt
		}
	} else if err := common.UnmarshalStrict(body, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	if info.ChannelType != constant.ChannelTypeAli || req.Model != info.OriginModelName {
		return service.TaskErrorWrapperLocal(fmt.Errorf("invalid DashScope Kling channel or model"), "invalid_request", 400)
	}
	req.Model = mapped.UpstreamModelName
	if req.Input.DraftID != "" && req.Model == constant.DashScopeKling45Preview {
		id, seconds, err := taskcommon.ResolveKlingDraft(c, info, req.Model, req.Input.DraftID)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_draft", 400)
		}
		req.Input.DraftID, a.draftSeconds, a.apiKey = id, seconds, info.ApiKey
	}
	if _, err := req.reservation(a.draftSeconds); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	a.kling = &req
	info.Action = constant.TaskActionGenerate
	return nil
}

func (r klingRequest) reservation(draftSeconds float64) (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
	if r.Model == constant.DashScopeKling45Preview {
		return r.previewReservation(draftSeconds)
	}
	if r.Input.DraftID != "" || r.Parameters.Resolution != "" || r.Parameters.DynamicRange != "" {
		return empty, fmt.Errorf("unsupported Kling 4.0 fields")
	}
	flash := strings.Contains(r.Model, "-flash-")
	omni := strings.Contains(r.Model, "-omni-reference-")
	switch r.Model {
	case "kling/kling-v4-video-generation", "kling/kling-v4-omni-reference-video-generation", "kling/kling-v4-flash-video-generation", "kling/kling-v4-flash-omni-reference-video-generation":
	default:
		return empty, fmt.Errorf("unsupported DashScope billable-second model")
	}
	p := r.Parameters
	mode := p.Mode
	limit := 30
	if flash {
		limit = 20
	}
	if mode == "" {
		mode = "pro"
		if flash {
			mode = "std"
		}
	}
	res := map[string]string{"std": "720P", "pro": "1080P", "4k": "4K"}[mode]
	if res == "" || flash && mode != "std" {
		return empty, fmt.Errorf("unsupported Kling mode")
	}
	if strings.TrimSpace(r.Input.Prompt) == "" && (omni || len(r.Input.Media) == 0) {
		return empty, fmt.Errorf("prompt required")
	}
	switch p.AspectRatio {
	case "", "16:9", "9:16", "1:1", "21:9":
	default:
		return empty, fmt.Errorf("invalid aspect_ratio")
	}
	counts := map[string]int{}
	for _, item := range r.Input.Media {
		if strings.TrimSpace(item.URL) == "" {
			return empty, fmt.Errorf("media URL required")
		}
		switch item.Type {
		case "first_frame":
		case "last_frame", "middle_frame":
			if flash && (!omni || item.Type == "middle_frame") {
				return empty, fmt.Errorf("unsupported frame type")
			}
		case "refer", "feature", "base":
			if !omni {
				return empty, fmt.Errorf("references require Kling Omni")
			}
		default:
			return empty, fmt.Errorf("invalid Kling media type")
		}
		counts[item.Type]++
	}
	videos := counts["feature"] + counts["base"]
	if counts["first_frame"] > 1 || counts["last_frame"] > 1 || counts["base"] > 1 || videos > 5 || len(r.Input.Media)-videos > 10 || p.KeepOriginalSound != nil && !(flash && omni && videos > 0) {
		return empty, fmt.Errorf("invalid Kling media combination")
	}
	output := limit
	if p.Duration != nil {
		output = *p.Duration
	}
	if output < 3 || output > limit {
		return empty, fmt.Errorf("invalid Kling duration")
	}
	billed := output
	if videos > 0 {
		billed += max(limit, output)
	}
	return relaycommon.MediaUsage{Reference: common.GetPointer(videos > 0), Resolution: res, Audio: common.GetPointer(true), BilledSeconds: float64(billed), OutputSeconds: float64(output)}, nil
}

func (r klingRequest) previewReservation(draftSeconds float64) (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
	p := r.Parameters
	res := strings.ToUpper(p.Resolution)
	if res == "" {
		res = "1080P"
	}
	if res != "480P" && res != "1080P" || p.DynamicRange != "" && p.DynamicRange != "sdr" ||
		p.Mode != "" && p.Mode != "pro" || p.KeepOriginalSound != nil && *p.KeepOriginalSound {
		return empty, fmt.Errorf("Kling 4.5 Preview requires 480p or 1080p SDR with native audio")
	}
	switch p.AspectRatio {
	case "", "21:9", "16:9", "9:16", "1:1", "4:3", "3:4":
	default:
		return empty, fmt.Errorf("invalid aspect_ratio")
	}
	seconds := float64(constant.Kling45MaxSeconds)
	if r.Input.DraftID != "" {
		if res != "1080P" || r.Input.Prompt != "" || len(r.Input.Media) != 0 || p.Duration != nil || p.AspectRatio != "" {
			return empty, fmt.Errorf("draft conversion inherits the draft inputs, duration and aspect ratio")
		}
		seconds = draftSeconds
	} else {
		if p.Duration != nil {
			seconds = float64(*p.Duration)
		}
		first, last := 0, 0
		for _, item := range r.Input.Media {
			switch item.Type {
			case "first_frame":
				first++
			case "last_frame":
				last++
			}
			if strings.TrimSpace(item.URL) == "" {
				return empty, fmt.Errorf("media URL required")
			}
		}
		if first+last != len(r.Input.Media) || first > 1 || last > first || first == 0 && strings.TrimSpace(r.Input.Prompt) == "" {
			return empty, fmt.Errorf("provide a prompt or a first frame with optional last frame")
		}
	}
	if !(seconds >= 3 && seconds <= constant.Kling45MaxSeconds) {
		return empty, fmt.Errorf("Kling 4.5 duration must be between 3 and 45 seconds")
	}
	return relaycommon.MediaUsage{Resolution: res, Audio: common.GetPointer(true), Reference: common.GetPointer(false), HDR: common.GetPointer(false), OutputSeconds: seconds, BilledSeconds: seconds}, nil
}

func (u *AliUsage) UnmarshalJSON(data []byte) error {
	type plain AliUsage
	var raw struct {
		*plain
		SR json.RawMessage `json:"SR"`
	}
	raw.plain = (*plain)(u)
	if err := common.Unmarshal(data, &raw); err != nil {
		return err
	}
	if len(raw.SR) == 0 {
		return nil
	}
	if strings.EqualFold(common.JsonRawMessageToString(raw.SR), "4k") {
		u.SR = 2160
		return nil
	}
	return common.Unmarshal(raw.SR, &u.SR)
}
