package wan3common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	DefaultDurationSeconds = 5
	MinDurationSeconds     = 2
	MaxWan30Seconds        = 30
	MaxDurationSeconds     = 45
)

var (
	size480p         = []string{"832*480", "480*832", "624*624"}
	size720p         = []string{"1280*720", "720*1280", "960*960", "1088*832", "832*1088"}
	size1080p        = []string{"1920*1080", "1080*1920", "1440*1440", "1632*1248", "1248*1632"}
	validResolutions = []string{"480P", "720P", "1080P", "4K"}
	validRatios      = []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}
)

type MediaItem struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// ParsedRequest is the normalized Wan3.0 request shared by DashScope Ali and BGWHCM.
// Non-empty strings and non-nil pointers represent explicitly provided fields.
type ParsedRequest struct {
	OriginModel      string
	UpstreamModel    string
	Prompt           string
	Media            []MediaItem
	NegativePrompt   string
	Template         string
	AudioURL         string
	HasExplicitMedia bool
	LegacyImageCount int

	Resolution        string
	SizeRaw           string
	SizeResolution    string
	SizeRatio         string
	Ratio             string
	Duration          *int
	Audio             *dto.BoolValue
	PromptExtend      *dto.BoolValue
	Watermark         *dto.BoolValue
	Seed              *int
	Copies            *int
	ReferenceTaskType string
	OutputFormat      string
	DynamicRange      string
	ReturnLastFrame   *dto.BoolValue

	TaskReq  relaycommon.TaskSubmitReq
	TopLevel map[string]json.RawMessage
}

type ParseOptions struct {
	AllowAutoDuration bool
}

// Adaptive generation may yield ratios outside the request enum.
func ValidOutputRatio(ratio string) bool {
	a, b, ok := strings.Cut(strings.TrimSpace(ratio), ":")
	x, e := strconv.ParseUint(a, 10, 32)
	y, f := strconv.ParseUint(b, 10, 32)
	return ok && e == nil && f == nil && x > 0 && y > 0
}

func ValidLastFrameURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

// Model mapping happens before validation. Only Wan 3.0 has a shorter
// combined input/output window. New DashScope models use the common cap.
func IsWan30Model(model string) bool {
	if _, base, _, ok := billing_setting.InferResolutionFromModelName(model); ok {
		model = base
	}
	return model == "wan3.0-video" || model == "wan3.0-video-prime"
}

func MaxOutputSeconds(model string) int {
	if IsWan30Model(model) {
		return MaxWan30Seconds
	}
	return MaxDurationSeconds
}

func IsHappyWanModel(model string) bool {
	return model == "happywan" || model == "happywan-prime"
}

func (p *ParsedRequest) EffectiveDuration() int {
	if p != nil && p.Duration != nil {
		return *p.Duration
	}
	return DefaultDurationSeconds
}

func (p *ParsedRequest) IsAutoDuration() bool {
	return p != nil && p.Duration != nil && *p.Duration == -1
}

func IsVideoMediaType(mediaType string) bool {
	t := strings.ToLower(strings.TrimSpace(mediaType))
	if t == "" {
		return false
	}
	return t == "reference_video" ||
		t == "video" ||
		strings.HasSuffix(t, "_video") ||
		strings.HasPrefix(t, "video_") ||
		strings.HasSuffix(t, "_clip")
}

func (p *ParsedRequest) InputVideoItems() []MediaItem {
	if p == nil || len(p.Media) == 0 {
		return nil
	}
	var videos []MediaItem
	for _, item := range p.Media {
		if IsVideoMediaType(item.Type) {
			videos = append(videos, item)
		}
	}
	return videos
}

func (p *ParsedRequest) HasInputVideo() bool {
	return len(p.InputVideoItems()) > 0
}

func SizeToResolution(size string) (string, error) {
	switch {
	case size == "3840*2160" || size == "4096*2160":
		return "4K", nil
	case lo.Contains(size480p, size):
		return "480P", nil
	case lo.Contains(size720p, size):
		return "720P", nil
	case lo.Contains(size1080p, size):
		return "1080P", nil
	default:
		return "", fmt.Errorf("invalid size: %s", size)
	}
}

func ParseSize(raw string) (resolution, ratio string, err error) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "x", "*")
	if normalized == "" {
		return "", "", fmt.Errorf("size cannot be empty")
	}
	if strings.Contains(normalized, "*") {
		resolution, err = SizeToResolution(normalized)
		if err != nil {
			return "", "", err
		}
		parts := strings.Split(normalized, "*")
		if len(parts) != 2 {
			return "", "", fmt.Errorf("invalid size: %s", raw)
		}
		w, errW := strconv.Atoi(parts[0])
		h, errH := strconv.Atoi(parts[1])
		if errW != nil || errH != nil || w <= 0 || h <= 0 {
			return "", "", fmt.Errorf("invalid size: %s", raw)
		}
		x, y := w, h
		for y != 0 {
			x, y = y, x%y
		}
		ratio = fmt.Sprintf("%d:%d", w/x, h/x)
		switch normalized {
		case "4096*2160":
			ratio = "DCI"
		case "832*480":
			ratio = "16:9"
		case "480*832":
			ratio = "9:16"
		case "1088*832", "1632*1248":
			ratio = "4:3"
		case "832*1088", "1248*1632":
			ratio = "3:4"
		}
		return resolution, ratio, nil
	}
	resolution = strings.ToUpper(normalized)
	if resolution != "4K" && !strings.HasSuffix(resolution, "P") {
		resolution += "P"
	}
	if !lo.Contains(validResolutions, resolution) {
		return "", "", fmt.Errorf("invalid size: %s", raw)
	}
	return resolution, "", nil
}

// ParseRequest reads the reusable request body, resolves model mapping on a copy,
// applies channel ParamOverride once (without mutating BodyStorage), and parses Wan3.0 fields.
func ParseRequest(c *gin.Context, info *relaycommon.RelayInfo) (*ParsedRequest, *taskdto.TaskError) {
	return ParseRequestWithOptions(c, info, ParseOptions{})
}

func ParseRequestWithOptions(c *gin.Context, info *relaycommon.RelayInfo, opts ParseOptions) (*ParsedRequest, *taskdto.TaskError) {
	var initialReq relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &initialReq); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if strings.TrimSpace(initialReq.Model) == "" {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("model field is required"), "missing_model", http.StatusBadRequest)
	}

	mappedInfo := *info
	if info.ChannelMeta != nil {
		meta := *info.ChannelMeta
		mappedInfo.ChannelMeta = &meta
	} else {
		mappedInfo.ChannelMeta = &relaycommon.ChannelMeta{}
	}
	native := c.Request.URL.Path == constant.DashScopeVideoPath
	alias := native && info.OriginModelName != "" && info.OriginModelName != initialReq.Model
	if alias {
		_, base, _, ok := billing_setting.InferResolutionFromModelName(info.OriginModelName)
		if !ok || base != initialReq.Model {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("model and authorized tier disagree"), "invalid_model", 400)
		}
		initialReq.Model = info.OriginModelName
	}
	mappedInfo.OriginModelName = initialReq.Model
	mappedInfo.UpstreamModelName = initialReq.Model
	if err := helper.ModelMappedHelper(c, &mappedInfo, nil); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}

	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if alias {
		body, err = sjson.SetBytes(body, "model", initialReq.Model)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "invalid_model", 400)
		}
	}
	if native {
		if _, base, _, ok := billing_setting.InferResolutionFromModelName(mappedInfo.UpstreamModelName); ok {
			mappedInfo.UpstreamModelName = base
		}
	}
	if len(mappedInfo.ParamOverride) > 0 {
		if native && gjson.GetBytes(body, "metadata").Exists() {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("Unsupported top-level field: metadata"), "invalid_request", http.StatusBadRequest)
		}
		body, err = relaycommon.ApplyParamOverrideWithRelayInfo(body, &mappedInfo)
		if err != nil {
			if overrideErr, ok := relaycommon.AsParamOverrideReturnError(err); ok {
				return nil, service.TaskErrorFromAPIError(relaycommon.NewAPIErrorFromParamOverride(overrideErr))
			}
			return nil, service.TaskErrorWrapperLocal(err, "invalid_parameter_override", http.StatusBadRequest)
		}
		info.ParamOverrideAudit = mappedInfo.ParamOverrideAudit

		// Shared channels may inject the compatibility endpoint's resolution field.
		// Native requests already enforce the alias tier. Drop only its exact duplicate.
		if native {
			tier, _, _, tiered := billing_setting.InferResolutionFromModelName(initialReq.Model)
			meta := gjson.GetBytes(body, "metadata")
			params := meta.Get("parameters")
			if tiered && len(meta.Map()) == 1 && len(params.Map()) == 1 && strings.EqualFold(params.Get("resolution").String(), tier) {
				body, err = sjson.DeleteBytes(body, "metadata")
				if err != nil {
					return nil, service.TaskErrorWrapperLocal(err, "invalid_parameter_override", http.StatusBadRequest)
				}
			}
		}
	}
	parsed, parseErr := ParseBodyWithOptions(body, mappedInfo.OriginModelName, mappedInfo.UpstreamModelName, opts)
	if parseErr == nil && parsed.Resolution == "4K" && info.MediaPricing == nil && billing_setting.GetBillingMode(parsed.OriginModel) != billing_setting.BillingModeVideoPerSecond {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("4K requires per-second video pricing"), "invalid_request", 400)
	}
	return parsed, parseErr
}

func ParseBody(body []byte, originModel, upstreamModel string) (*ParsedRequest, *taskdto.TaskError) {
	return ParseBodyWithOptions(body, originModel, upstreamModel, ParseOptions{})
}

func ParseBodyWithOptions(body []byte, originModel, upstreamModel string, opts ParseOptions) (*ParsedRequest, *taskdto.TaskError) {
	badReq := func(code string, err error) *taskdto.TaskError {
		return service.TaskErrorWrapperLocal(err, code, http.StatusBadRequest)
	}

	var topRaw map[string]json.RawMessage
	if err := common.Unmarshal(body, &topRaw); err != nil || topRaw == nil {
		return nil, badReq("invalid_request", fmt.Errorf("request body must be a JSON object"))
	}
	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		return nil, badReq("invalid_request", err)
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, badReq("missing_model", fmt.Errorf("model field is required"))
	}
	if originModel != "" && req.Model != originModel {
		return nil, badReq("invalid_parameter_override", fmt.Errorf("use model mapping to change the model"))
	}

	var metadataRaw map[string]json.RawMessage
	if rawMeta, ok := topRaw["metadata"]; ok && !isJSONNull(rawMeta) {
		var metaStr string
		if common.Unmarshal(rawMeta, &metaStr) == nil {
			if strings.TrimSpace(metaStr) != "" && (common.Unmarshal([]byte(metaStr), &metadataRaw) != nil || metadataRaw == nil) {
				return nil, badReq("invalid_request", fmt.Errorf("metadata must be an object"))
			}
		} else if common.Unmarshal(rawMeta, &metadataRaw) != nil || metadataRaw == nil {
			return nil, badReq("invalid_request", fmt.Errorf("metadata must be an object"))
		}
	}
	if rawMetaModel, ok := metadataRaw["model"]; ok && !isJSONNull(rawMetaModel) {
		var metaModel string
		if err := common.Unmarshal(rawMetaModel, &metaModel); err != nil {
			return nil, badReq("invalid_request", fmt.Errorf("metadata.model must be a string"))
		}
		if metaModel != "" && metaModel != req.Model && (upstreamModel == "" || metaModel != upstreamModel) {
			return nil, badReq("invalid_request", fmt.Errorf("can't change model with metadata"))
		}
	}

	extractObj := func(src map[string]json.RawMessage, key string) (map[string]json.RawMessage, error) {
		raw, ok := src[key]
		if !ok {
			return nil, nil
		}
		var obj map[string]json.RawMessage
		if isJSONNull(raw) || common.Unmarshal(raw, &obj) != nil || obj == nil {
			return nil, fmt.Errorf("%s must be an object", key)
		}
		return obj, nil
	}
	topInput, err := extractObj(topRaw, "input")
	if err != nil {
		return nil, badReq("invalid_request", err)
	}
	topParams, err := extractObj(topRaw, "parameters")
	if err != nil {
		return nil, badReq("invalid_request", err)
	}
	metaInput, err := extractObj(metadataRaw, "input")
	if err != nil {
		return nil, badReq("invalid_request", err)
	}
	metaParams, err := extractObj(metadataRaw, "parameters")
	if err != nil {
		return nil, badReq("invalid_request", err)
	}

	// Merge parameters: flat -> parameters -> metadata.parameters.
	mergedParams := make(map[string]json.RawMessage)
	for _, key := range []string{"audio", "ratio", "resolution", "size", "prompt_extend", "watermark", "seed", "reference_task_type", "output_format", "dynamic_range", "return_last_frame"} {
		if raw, ok := topRaw[key]; ok {
			mergedParams[key] = raw
		}
	}
	if err := mergeDurationSource(mergedParams, topRaw, "top-level"); err != nil {
		return nil, badReq("invalid_request", err)
	}
	for _, layer := range []struct {
		name string
		obj  map[string]json.RawMessage
	}{{"parameters", topParams}, {"metadata.parameters", metaParams}} {
		if layer.obj == nil {
			continue
		}
		if err := mergeDurationSource(mergedParams, layer.obj, layer.name); err != nil {
			return nil, badReq("invalid_request", err)
		}
		for k, v := range layer.obj {
			if k != "duration" && k != "seconds" {
				mergedParams[k] = v
			}
		}
	}

	// Check copies / n across all supported layers.
	var copiesVal *int
	for _, layer := range []struct {
		name string
		obj  map[string]json.RawMessage
	}{
		{"top-level", topRaw}, {"parameters", topParams}, {"input", topInput},
		{"metadata", metadataRaw}, {"metadata.parameters", metaParams}, {"metadata.input", metaInput},
	} {
		var layerVal *int
		for _, field := range []string{"copies", "n"} {
			raw, ok := layer.obj[field]
			if !ok {
				continue
			}
			v, err := parseStrictInt(raw, field)
			if err != nil {
				return nil, badReq("invalid_request", fmt.Errorf("%s %w", layer.name, err))
			}
			if layerVal != nil && *layerVal != v {
				return nil, badReq("invalid_request", fmt.Errorf("conflicting copies/n values in %s", layer.name))
			}
			layerVal = &v
		}
		if layerVal != nil {
			copiesVal = layerVal
		}
	}

	mergedInput := make(map[string]json.RawMessage)
	for _, obj := range []map[string]json.RawMessage{topInput, metaInput} {
		for k, v := range obj {
			mergedInput[k] = v
		}
	}

	parsed := &ParsedRequest{
		OriginModel:   req.Model,
		UpstreamModel: lo.Ternary(upstreamModel != "", upstreamModel, req.Model),
		Copies:        copiesVal,
		TaskReq:       req,
		TopLevel:      topRaw,
	}
	if err := parseInputFields(parsed, req, mergedInput); err != nil {
		return nil, badReq("invalid_request", err)
	}
	if err := parseParameterFields(parsed, mergedParams, opts); err != nil {
		return nil, badReq("invalid_request", err)
	}

	if err := validateDynamicRange(parsed, mergedParams); err != nil {
		return nil, badReq("invalid_request", err)
	}
	if parsed.TaskReq.Metadata == nil {
		parsed.TaskReq.Metadata = make(map[string]any)
	}
	parsed.TaskReq.Metadata["input"] = rawMapToAnyMap(mergedInput)
	parsed.TaskReq.Metadata["parameters"] = rawMapToAnyMap(mergedParams)
	return parsed, nil
}

func validateDynamicRange(p *ParsedRequest, params map[string]json.RawMessage) error {
	if raw, ok := params["dynamic_range"]; ok {
		if IsWan30Model(p.UpstreamModel) || common.Unmarshal(raw, &p.DynamicRange) != nil || (p.DynamicRange != "hdr" && p.DynamicRange != "sdr") {
			return fmt.Errorf("unsupported dynamic_range for this video model")
		}
	}
	tier, _, _, _ := billing_setting.InferResolutionFromModelName(p.OriginModel)
	if tier != "4K" && p.Resolution != "4K" && p.SizeResolution != "4K" {
		if p.DynamicRange == "hdr" || p.Ratio == "UHD" || p.Ratio == "DCI" {
			return fmt.Errorf("HDR, UHD and DCI require 4K resolution")
		}
		return nil
	}
	for _, r := range []string{tier, p.Resolution, p.SizeResolution} {
		if r != "" && r != "4K" {
			return fmt.Errorf("conflicting 4K resolution")
		}
	}
	model := p.UpstreamModel
	if _, base, _, ok := billing_setting.InferResolutionFromModelName(model); ok {
		model = base
	}
	if model == "happywan" || model == "happywan-prime-us" || IsWan30Model(model) || p.OutputFormat == "mov" {
		return fmt.Errorf("4K requires a compatible model and mp4 output")
	}
	for _, item := range p.Media {
		if item.Type == "first_frame" || item.Type == "last_frame" {
			return fmt.Errorf("4K is unavailable for frame-based generation")
		}
	}
	p.Resolution = "4K"
	return nil
}

func mergeDurationSource(target, src map[string]json.RawMessage, name string) error {
	rawDur, hasDur := src["duration"]
	rawSec, hasSec := src["seconds"]
	if !hasDur && !hasSec {
		return nil
	}
	var durVal, secVal int
	if hasDur {
		v, err := parseStrictInt(rawDur, "duration")
		if err != nil {
			return fmt.Errorf("%s %w", name, err)
		}
		durVal = v
	}
	if hasSec {
		v, err := parseStrictInt(rawSec, "seconds")
		if err != nil {
			return fmt.Errorf("%s %w", name, err)
		}
		secVal = v
	}
	if hasDur && hasSec && durVal != secVal {
		return fmt.Errorf("conflicting duration (%d) and seconds (%d) in %s", durVal, secVal, name)
	}
	if hasDur {
		target["duration"] = rawDur
	} else {
		target["duration"] = rawSec
	}
	return nil
}

func parseInputFields(parsed *ParsedRequest, req relaycommon.TaskSubmitReq, mergedInput map[string]json.RawMessage) error {
	parsed.Prompt = req.Prompt
	if rawPrompt, ok := mergedInput["prompt"]; ok {
		if isJSONNull(rawPrompt) {
			return fmt.Errorf("input.prompt cannot be null")
		}
		if err := common.Unmarshal(rawPrompt, &parsed.Prompt); err != nil {
			return fmt.Errorf("input.prompt must be a string")
		}
	}
	var firstFrameURL, lastFrameURL, imgURL, audioURL string
	for _, field := range []struct {
		key string
		dst *string
	}{
		{"negative_prompt", &parsed.NegativePrompt},
		{"template", &parsed.Template},
		{"first_frame_url", &firstFrameURL},
		{"last_frame_url", &lastFrameURL},
		{"img_url", &imgURL},
		{"audio_url", &audioURL},
	} {
		if raw, ok := mergedInput[field.key]; ok && !isJSONNull(raw) {
			if err := common.Unmarshal(raw, field.dst); err != nil {
				return fmt.Errorf("input.%s must be a string", field.key)
			}
		}
	}
	parsed.AudioURL = strings.TrimSpace(audioURL)

	if rawMedia, ok := mergedInput["media"]; ok {
		if isJSONNull(rawMedia) {
			return fmt.Errorf("input.media must be an array")
		}
		var media []MediaItem
		if err := common.Unmarshal(rawMedia, &media); err != nil {
			return fmt.Errorf("input.media must be an array of {type, url} objects")
		}
		parsed.Media = media
		parsed.HasExplicitMedia = len(media) > 0
	}

	for _, img := range req.Images {
		if strings.TrimSpace(img) != "" {
			parsed.LegacyImageCount++
		}
	}
	if len(parsed.Media) == 0 {
		for _, item := range []MediaItem{
			{Type: "first_frame", URL: FirstNonEmpty(firstFrameURL, imgURL, FirstTaskImage(req))},
			{Type: "last_frame", URL: FirstNonEmpty(lastFrameURL, SecondTaskImage(req))},
			{Type: "reference_audio", URL: parsed.AudioURL},
		} {
			if item.URL != "" {
				parsed.Media = append(parsed.Media, item)
			}
		}
	}
	return nil
}

func parseParameterFields(parsed *ParsedRequest, mergedParams map[string]json.RawMessage, opts ParseOptions) error {
	if rawDur, ok := mergedParams["duration"]; ok {
		v, err := parseStrictInt(rawDur, "duration")
		if err != nil {
			return err
		}
		parsed.Duration = &v
	}
	maxDuration := min(MaxOutputSeconds(parsed.UpstreamModel), relaycommon.MaxTaskDurationSeconds)
	effDur := parsed.EffectiveDuration()
	if !(opts.AllowAutoDuration && parsed.IsAutoDuration()) && (effDur < MinDurationSeconds || effDur > maxDuration) {
		return fmt.Errorf("video duration must be between %d and %d seconds", MinDurationSeconds, maxDuration)
	}

	if rawSize, ok := mergedParams["size"]; ok {
		var s string
		if isJSONNull(rawSize) || common.Unmarshal(rawSize, &s) != nil {
			return fmt.Errorf("size must be a string")
		}
		if strings.TrimSpace(s) != "" {
			res, ratio, err := ParseSize(s)
			if err != nil {
				return err
			}
			parsed.SizeRaw, parsed.SizeResolution, parsed.SizeRatio = s, res, ratio
		}
	}
	if rawRes, ok := mergedParams["resolution"]; ok {
		var r string
		if isJSONNull(rawRes) || common.Unmarshal(rawRes, &r) != nil {
			return fmt.Errorf("resolution must be a string")
		}
		norm, valid := billing_setting.NormalizeVideoResolution(r)
		if !valid || !lo.Contains(validResolutions, norm) {
			return fmt.Errorf("video resolution must be 480P, 720P, 1080P, or 4K")
		}
		parsed.Resolution = norm
	}
	if rawRatio, ok := mergedParams["ratio"]; ok {
		var r string
		if isJSONNull(rawRatio) || common.Unmarshal(rawRatio, &r) != nil {
			return fmt.Errorf("ratio must be a string")
		}
		trimmed := strings.TrimSpace(r)
		if trimmed != "UHD" && trimmed != "DCI" && !lo.Contains(validRatios, trimmed) {
			return fmt.Errorf("invalid video ratio")
		}
		parsed.Ratio = trimmed
	}
	for _, bf := range []struct {
		key string
		dst **dto.BoolValue
	}{
		{"audio", &parsed.Audio},
		{"prompt_extend", &parsed.PromptExtend},
		{"watermark", &parsed.Watermark},
	} {
		if raw, ok := mergedParams[bf.key]; ok {
			trimmed := bytes.TrimSpace(raw)
			var b dto.BoolValue
			if len(trimmed) == 0 || isJSONNull(trimmed) || common.Unmarshal(trimmed, &b) != nil {
				return fmt.Errorf("%s must be a boolean", bf.key)
			}
			*bf.dst = &b
		}
	}
	if !IsWan30Model(parsed.UpstreamModel) {
		for _, field := range []struct {
			key     string
			dst     *string
			allowed []string
		}{
			{"reference_task_type", &parsed.ReferenceTaskType, []string{"auto", "reference", "edit", "extend"}},
			{"output_format", &parsed.OutputFormat, []string{"mp4", "mov"}},
		} {
			if raw, ok := mergedParams[field.key]; ok {
				if common.Unmarshal(raw, field.dst) != nil || !lo.Contains(field.allowed, *field.dst) {
					return fmt.Errorf("invalid video %s", field.key)
				}
			}
		}
		switch parsed.ReferenceTaskType {
		case "edit", "extend":
			if !parsed.HasInputVideo() {
				return fmt.Errorf("reference_task_type=%s requires a reference video", parsed.ReferenceTaskType)
			}
			if parsed.Ratio != "" && parsed.Ratio != "adaptive" || parsed.SizeRatio != "" {
				return fmt.Errorf("reference_task_type=%s requires adaptive ratio", parsed.ReferenceTaskType)
			}
			parsed.Ratio = "adaptive"
			if parsed.ReferenceTaskType == "edit" {
				if !opts.AllowAutoDuration || parsed.Duration != nil && !parsed.IsAutoDuration() {
					return fmt.Errorf("video edit requires automatic duration (-1)")
				}
				parsed.Duration = lo.ToPtr(-1)
			}
		}
		if raw, ok := mergedParams["return_last_frame"]; ok {
			var flag dto.BoolValue
			if isJSONNull(raw) || common.Unmarshal(raw, &flag) != nil {
				return fmt.Errorf("return_last_frame must be a boolean")
			}
			parsed.ReturnLastFrame = &flag
		}
	}
	if rawSeed, ok := mergedParams["seed"]; ok {
		v, err := parseStrictInt(rawSeed, "seed")
		if err != nil {
			return err
		}
		if v < -1 || v > 2147483647 {
			return fmt.Errorf("seed must be -1 or between 0 and 2147483647")
		}
		parsed.Seed = &v
	}
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func parseStrictInt(raw json.RawMessage, field string) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isJSONNull(trimmed) {
		return 0, fmt.Errorf("%s must be an integer", field)
	}
	s := string(trimmed)
	if trimmed[0] == '"' {
		if err := common.Unmarshal(trimmed, &s); err != nil {
			return 0, fmt.Errorf("invalid %s", field)
		}
		s = strings.TrimSpace(s)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < -2147483648 || v > 2147483647 {
		return 0, fmt.Errorf("%s must be an integer", field)
	}
	return int(v), nil
}

func rawMapToAnyMap(rawMap map[string]json.RawMessage) map[string]any {
	out := make(map[string]any, len(rawMap))
	for k, raw := range rawMap {
		var v any
		if common.Unmarshal(raw, &v) == nil {
			out[k] = v
		}
	}
	return out
}

func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func FirstTaskImage(req relaycommon.TaskSubmitReq) string {
	if img := strings.TrimSpace(req.Image); img != "" {
		return img
	}
	for _, img := range req.Images {
		if t := strings.TrimSpace(img); t != "" {
			return t
		}
	}
	return strings.TrimSpace(req.InputReference)
}

func SecondTaskImage(req relaycommon.TaskSubmitReq) string {
	n := 0
	for _, img := range req.Images {
		if t := strings.TrimSpace(img); t != "" {
			n++
			if n == 2 {
				return t
			}
		}
	}
	return ""
}
