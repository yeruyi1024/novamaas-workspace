package doubao

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

var seedanceModel = regexp.MustCompile(`^(?:doubao-)?seedance-2-(0|5|6)(?:-(fast|mini|flash))?(?:-[0-9]{6})?$`)

// Preserve top-level compatibility fields alongside metadata. Ambiguous inputs
// must not be silently discarded or override the model selected by routing.
func seedanceRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	if strings.HasPrefix(c.ContentType(), "multipart/") {
		return fmt.Errorf("metered Seedance requests require JSON")
	}
	var req relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return err
	}
	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return err
	}
	if raw["metadata"] != nil && req.Metadata == nil {
		return fmt.Errorf("invalid metadata")
	}
	if req.Metadata == nil {
		req.Metadata = map[string]any{}
	}
	if req.Image != "" {
		req.Images = append(req.Images, req.Image)
	}
	for _, key := range []string{"content", "resolution", "ratio", "duration", "omni_reference_task_type", "seed", "generate_audio", "watermark", "return_last_frame", "frames"} {
		if v, ok := raw[key]; ok {
			if _, duplicate := req.Metadata[key]; duplicate || v == nil {
				return fmt.Errorf("ambiguous %s", key)
			}
			req.Metadata[key] = v
		}
	}
	if req.Seconds != "" {
		seconds, err := strconv.Atoi(req.Seconds)
		if err != nil || req.Metadata["duration"] != nil {
			return fmt.Errorf("invalid or conflicting seconds")
		}
		req.Metadata["duration"] = seconds
		req.Seconds = ""
	}
	if req.Metadata["content"] != nil && len(req.Images) > 0 {
		return fmt.Errorf("use either content or images")
	}
	if req.Size != "" {
		if req.Metadata["resolution"] != nil {
			return fmt.Errorf("conflicting size and resolution")
		}
		res, ok := b.NormalizeVideoResolution(req.Size)
		if !ok {
			return fmt.Errorf("invalid video size")
		}
		req.Metadata["resolution"] = strings.ToLower(res)
	}
	if req.InputReference != "" {
		return fmt.Errorf("use content for Seedance references")
	}
	if req.Model == "" || req.Model != info.OriginModelName {
		return fmt.Errorf("invalid model")
	}
	info.Action = constant.TaskActionGenerate
	c.Set("task_request", req)
	return nil
}

func (a *TaskAdaptor) MediaReservation(_ *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
	var req struct {
		Model, Resolution, Ratio string
		Content                  []ContentItem
		Duration, Frames         *int
		TaskType                 string `json:"omni_reference_task_type"`
	}
	if err := common.Unmarshal(body, &req); err != nil {
		return empty, err
	}
	match := seedanceModel.FindStringSubmatch(req.Model)
	if req.Model != info.UpstreamModelName || match == nil || p.Mode != b.MediaTokens || len(req.Content) == 0 || req.Frames != nil {
		return empty, fmt.Errorf("unsupported Seedance model, frames or billing unit")
	}
	family, variant := match[1], match[2]
	if family == "0" && variant == "flash" || family != "0" && (variant == "fast" || variant == "mini") {
		return empty, fmt.Errorf("unsupported Seedance variant")
	}
	resolution := strings.ToUpper(req.Resolution)
	if resolution == "" {
		resolution = "720P"
	}
	// Largest documented output area across the six aspect ratios in each tier.
	area := map[string]int{"480P": 992 * 432, "720P": 1112 * 834, "1080P": 2206 * 946, "4K": 3326 * 2494}[resolution]
	if area == 0 || family == "6" && variant == "" && resolution == "480P" || variant != "" && (resolution == "4K" || resolution == "1080P" && family != "6") {
		return empty, fmt.Errorf("unsupported Seedance resolution %q", req.Resolution)
	}
	images, videos, audios, texts := 0, 0, 0, 0
	var firstFrame, lastFrame, referenceImage bool
	for _, part := range req.Content {
		switch part.Type {
		case "text":
			if strings.Contains(part.Text, "--") {
				return empty, fmt.Errorf("use structured Seedance parameters")
			}
			if strings.TrimSpace(part.Text) != "" {
				texts++
			}
		case "image_url":
			if part.ImageURL == nil || part.ImageURL.URL == "" {
				return empty, fmt.Errorf("missing image reference")
			}
			switch part.Role {
			case "first_frame":
				firstFrame = true
			case "last_frame":
				lastFrame = true
			case "reference_image":
				referenceImage = true
			}
			images++
		case "video_url":
			if part.VideoURL == nil || part.VideoURL.URL == "" || part.Role != "reference_video" {
				return empty, fmt.Errorf("invalid reference_video")
			}
			videos++
		case "audio_url":
			if part.AudioURL == nil || part.AudioURL.URL == "" || part.Role != "reference_audio" {
				return empty, fmt.Errorf("invalid reference_audio")
			}
			audios++
		default:
			return empty, fmt.Errorf("unsupported Seedance content type")
		}
	}
	maxImages, maxClips, maxDuration := 30, 10, 30
	if family == "0" {
		maxImages, maxClips, maxDuration = 9, 3, 15
	} else if variant == "flash" {
		maxImages, maxClips = 10, 5
	}
	if images > maxImages || videos > maxClips || audios > maxClips || texts > 1 || images+videos+audios+texts == 0 || family == "0" && audios > 0 && images+videos == 0 {
		return empty, fmt.Errorf("invalid Seedance content counts")
	}
	duration := maxDuration
	if req.Duration != nil && *req.Duration != -1 {
		duration = *req.Duration
		if duration < 4 || duration > maxDuration {
			return empty, fmt.Errorf("invalid Seedance duration")
		}
	}
	switch req.Ratio {
	case "", "adaptive", "16:9", "4:3", "1:1", "3:4", "9:16", "21:9":
	default:
		return empty, fmt.Errorf("invalid ratio")
	}
	adaptive := req.Ratio == "" || req.Ratio == "adaptive"
	if family == "0" && req.TaskType != "" || family != "0" && (firstFrame || lastFrame) && !adaptive {
		return empty, fmt.Errorf("unsupported task type or frame ratio")
	}
	switch req.TaskType {
	case "", "auto", "reference":
	case "edit", "extend":
		if videos == 0 || !adaptive || req.TaskType == "edit" && req.Duration != nil && *req.Duration != -1 {
			return empty, fmt.Errorf("invalid Seedance edit/extend parameters")
		}
	default:
		return empty, fmt.Errorf("invalid omni_reference_task_type")
	}
	// Both native and compatible requests reach this point with their final
	// content. Task labels describe all inputs, not just billable video references.
	if info.TaskRelayInfo != nil {
		switch {
		case videos > 0 || audios > 0 || referenceImage:
			info.Action = constant.TaskActionReferenceGenerate
		case firstFrame && lastFrame:
			info.Action = constant.TaskActionFirstTailGenerate
		case images > 0:
			info.Action = constant.TaskActionGenerate
		default:
			info.Action = constant.TaskActionTextGenerate
		}
	}
	// Ark's formula is for reservation only. For adaptive duration and reference
	// inputs use the protocol limits, never a negative or client-reported length.
	if videos > 0 {
		duration += maxDuration
	}
	tokens := (int64(duration)*int64(area)*24 + 1023) / 1024
	return relaycommon.MediaUsage{Tokens: int(tokens), Reference: common.GetPointer(videos > 0), Resolution: resolution}, nil
}
