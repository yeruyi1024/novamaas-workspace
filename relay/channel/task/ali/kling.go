package ali

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// DashScope Kling 4 reports billable duration. No fields from the direct
// Kuaishou API (in particular unit deductions) participate in this protocol.
type klingRequest struct {
	Model string `json:"model"`
	Input struct {
		Prompt string          `json:"prompt,omitempty"`
		Media  []AliVideoMedia `json:"media,omitempty"`
	} `json:"input"`
	Parameters struct {
		Mode              string `json:"mode,omitempty"`
		Duration          *int   `json:"duration,omitempty"`
		AspectRatio       string `json:"aspect_ratio,omitempty"`
		Audio             *bool  `json:"audio,omitempty"`
		Watermark         *bool  `json:"watermark,omitempty"`
		KeepOriginalSound *bool  `json:"keep_original_sound,omitempty"`
	} `json:"parameters"`
}

func (a *TaskAdaptor) validateKling(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	mapped := *info
	meta := *info.ChannelMeta
	mapped.ChannelMeta = &meta
	mapped.UpstreamModelName = info.OriginModelName
	if err := helper.ModelMappedHelper(c, &mapped, nil); err != nil {
		return service.TaskErrorWrapperLocal(err, "model_mapping_failed", 400)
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
	if c.Request.URL.Path != constant.DashScopeVideoPath {
		var compat struct {
			Model    string          `json:"model"`
			Prompt   string          `json:"prompt"`
			Metadata json.RawMessage `json:"metadata"`
		}
		if err := common.UnmarshalStrict(body, &compat); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
		}
		if err := common.UnmarshalStrict(compat.Metadata, &req); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_metadata", 400)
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
	if _, err := req.reservation(); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	a.kling = &req
	info.Action = constant.TaskActionGenerate
	return nil
}

func (r klingRequest) reservation() (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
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
