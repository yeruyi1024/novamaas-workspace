package kling

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	ChannelName = "kling"

	kling4ModelName      = "kling-4.0"
	kling4FlashModelName = "kling-4.0-flash"
	kling4MinSeconds     = 3
	kling4MaxSeconds     = 30
	kling4MaxUploadBytes = 10 * 1024 * 1024
)

var ModelList = []string{
	"kling-v1",
	"kling-v1-6",
	"kling-v2-master",
	"kling-v2-5-turbo",
	"kling-v2-6",
	"kling-v3",
	kling4ModelName, kling4FlashModelName, constant.Kling45Preview,
}

type aspectRatioSpec struct {
	label  string
	width  float64
	height float64
}

// Official Kling 4.0 aspect ratios (text-to-video and omni-video).
var kling4AspectRatios = []aspectRatioSpec{
	{label: "16:9", width: 16, height: 9},
	{label: "9:16", width: 9, height: 16},
	{label: "1:1", width: 1, height: 1},
	{label: "21:9", width: 21, height: 9},
	{label: "4:3", width: 4, height: 3},
	{label: "3:4", width: 3, height: 4},
}

var kling4UnsupportedOptionFields = []string{"callback_url", "external_task_id"}

type kling4VideoInput struct {
	Type string
	URL  string
}

type kling4SubmissionState struct {
	native       bool
	endpoint     string
	rawBody      []byte
	builtBody    map[string]any
	resolution   string
	hdr          bool
	duration     *int // nil when omitted (Kling chooses duration)
	videoInputs  []kling4VideoInput
	draftSeconds float64
}

type klingFlexFloat struct {
	Raw     string
	Value   float64
	Present bool
}

func (f *klingFlexFloat) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var s string
	if trimmed[0] == '"' {
		if err := common.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
	} else {
		s = string(trimmed)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return err
	}
	f.Raw = s
	f.Value = v
	f.Present = true
	return nil
}

type kling4Output struct {
	ID           string         `json:"id"`
	ExpiresAt    int64          `json:"expires_at"`
	Resolution   string         `json:"resolution"`
	DynamicRange string         `json:"dynamic_range"`
	Type         string         `json:"type"`
	URL          string         `json:"url"`
	Duration     klingFlexFloat `json:"duration"`
}

type kling4Usage struct {
	OutputDuration klingFlexFloat `json:"output_duration"`
	InputDuration  klingFlexFloat `json:"input_duration"`
}

type kling4TaskEntry struct {
	ID         string         `json:"id"`
	Status     string         `json:"status"`
	Message    string         `json:"message"`
	CreateTime int64          `json:"create_time"`
	UpdateTime int64          `json:"update_time"`
	Outputs    []kling4Output `json:"outputs"`
	Usage      *kling4Usage   `json:"usage"`
}

type kling4Envelope struct {
	Code      int             `json:"code"`
	Message   string          `json:"message"`
	RequestID string          `json:"request_id"`
	Data      json.RawMessage `json:"data"`
}

func isKling4Model(modelName string) bool {
	name := strings.ToLower(strings.TrimSpace(modelName))
	return name == kling4ModelName || name == kling4FlashModelName || name == constant.Kling45Preview
}

func klingDurationLimit(name string) int {
	switch strings.ToLower(name) {
	case constant.Kling45Preview:
		return constant.Kling45MaxSeconds
	case kling4FlashModelName:
		return 20
	default:
		return kling4MaxSeconds
	}
}

func kling4ActionForEndpoint(endpoint string) string {
	switch endpoint {
	case constant.Kling4EndpointImageToVideo:
		return constant.TaskActionGenerate
	case constant.Kling4EndpointOmniVideo:
		return constant.TaskActionReferenceGenerate
	default:
		return constant.TaskActionTextGenerate
	}
}

func isKling4VideoInputType(t string) bool {
	switch strings.TrimSpace(t) {
	case "feature_video", "base_video", "element":
		return true
	default:
		return false
	}
}

func isKling4OmniContentType(t string) bool {
	switch strings.TrimSpace(t) {
	case "refer_image", "feature_video", "base_video", "element", "voice":
		return true
	default:
		return false
	}
}

// IsKling4ReplyBytes detects a Kling 4.0 create/query response envelope.
// Kling 4.0 responses carry data as an array (GET /tasks) or an object with id
// and no legacy task_id (POST /{endpoint}/kling-4.0).
func IsKling4ReplyBytes(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return false
	}
	data := gjson.GetBytes(trimmed, "data")
	if !data.Exists() {
		return false
	}
	if data.IsArray() {
		return true
	}
	if data.IsObject() {
		return data.Get("id").Exists() && !data.Get("task_id").Exists()
	}
	return false
}

func isKling4FetchBody(body map[string]any) bool {
	if flag, ok := body["kling4"].(bool); ok && flag {
		return true
	}
	if upstream, ok := body["upstream_model"].(string); ok && isKling4Model(upstream) {
		return true
	}
	if origin, ok := body["model"].(string); ok && isKling4Model(origin) {
		return true
	}
	if action, ok := body["action"].(string); ok && action == constant.TaskActionReferenceGenerate {
		return true
	}
	switch raw := body["task_data"].(type) {
	case []byte:
		if IsKling4ReplyBytes(raw) {
			return true
		}
	case json.RawMessage:
		if IsKling4ReplyBytes(raw) {
			return true
		}
	case string:
		if IsKling4ReplyBytes([]byte(raw)) {
			return true
		}
	}
	return false
}

func resolveMappedUpstreamModel(c *gin.Context, info *relaycommon.RelayInfo, originModel string) (string, error) {
	originModel = strings.TrimSpace(originModel)
	if originModel == "" {
		return "", nil
	}
	var mappedInfo relaycommon.RelayInfo
	if info != nil {
		mappedInfo = *info
		if info.ChannelMeta != nil {
			cm := *info.ChannelMeta
			mappedInfo.ChannelMeta = &cm
		}
	}
	if mappedInfo.ChannelMeta == nil {
		mappedInfo.ChannelMeta = &relaycommon.ChannelMeta{}
	}
	mappedInfo.OriginModelName = originModel
	mappedInfo.UpstreamModelName = originModel
	if c != nil {
		if err := helper.ModelMappedHelper(c, &mappedInfo, nil); err != nil {
			return "", err
		}
	}
	return strings.TrimSpace(mappedInfo.UpstreamModelName), nil
}

func parseKlingDurationInt(raw any, minVal, maxVal int) (int, error) {
	errMsg := fmt.Errorf("duration must be an integer from %d to %d", minVal, maxVal)
	if minVal == 1 && maxVal == relaycommon.MaxTaskDurationSeconds {
		errMsg = fmt.Errorf("duration must be a positive integer of at most %d", maxVal)
	}
	var f float64
	switch v := raw.(type) {
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case float64:
		f = v
	case json.Number:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v.String()), 64)
		if err != nil {
			return 0, errMsg
		}
		f = parsed
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 0, errMsg
		}
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, errMsg
		}
		f = parsed
	default:
		return 0, errMsg
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, errMsg
	}
	if f < float64(minVal) || f > float64(maxVal) {
		return 0, errMsg
	}
	return int(f), nil
}

func parseKling4Size(size string) (float64, float64, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(size)), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("size must be WIDTHxHEIGHT, such as 1280x720")
	}
	w, errW := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if errW != nil || errH != nil || math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("size must be WIDTHxHEIGHT, such as 1280x720")
	}
	return w, h, nil
}

func nearestKling4AspectRatio(width, height float64) string {
	nearest := kling4AspectRatios[0].label
	bestDistance := math.Inf(1)
	target := math.Log(width / height)
	for _, spec := range kling4AspectRatios {
		dist := math.Abs(target - math.Log(spec.width/spec.height))
		if dist < bestDistance {
			bestDistance = dist
			nearest = spec.label
		}
	}
	return nearest
}

func kling4NormalizedResolution(raw string) string {
	switch res := strings.ToLower(strings.TrimSpace(raw)); res {
	case "480p", "720p", "1080p", "4k":
		return res
	default:
		return ""
	}
}

func inspectKling4Body(endpoint string, body map[string]any, modelName string) (*kling4SubmissionState, error) {
	if body == nil {
		return nil, fmt.Errorf("request body must be a JSON object")
	}

	if optRaw, exists := body["options"]; exists && optRaw != nil {
		optMap, ok := optRaw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("options must be an object")
		}
		for _, field := range kling4UnsupportedOptionFields {
			if val, ok := optMap[field]; ok && val != nil {
				if s, isStr := val.(string); !isStr || strings.TrimSpace(s) != "" {
					return nil, fmt.Errorf("options.%s is not supported; query the task instead", field)
				}
			}
		}
	}

	state := &kling4SubmissionState{
		endpoint:   endpoint,
		resolution: "1080p",
	}

	preview := strings.EqualFold(modelName, constant.Kling45Preview)
	flash := strings.EqualFold(modelName, kling4FlashModelName)
	var originalAudio bool
	if flash {
		state.resolution = "720p"
	}
	if settingsRaw, exists := body["settings"]; exists && settingsRaw != nil {
		settingsMap, ok := settingsRaw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("settings must be an object")
		}
		if audio, ok := settingsMap["audio"].(string); ok {
			if audio != "native" && audio != "original" {
				return nil, fmt.Errorf("settings.audio must be native or original")
			}
			originalAudio = audio == "original"
		}
		if resRaw, hasRes := settingsMap["resolution"]; hasRes && resRaw != nil {
			resStr, ok := resRaw.(string)
			if !ok {
				return nil, fmt.Errorf("settings.resolution must be a string")
			}
			state.resolution = kling4NormalizedResolution(resStr)
			if state.resolution == "" {
				return nil, fmt.Errorf("unsupported settings.resolution")
			}
		}
		if raw, ok := settingsMap["dynamic_range"]; ok {
			if raw != "sdr" && raw != "hdr" {
				return nil, fmt.Errorf("invalid settings.dynamic_range")
			}
			state.hdr = raw == "hdr"
			if state.hdr && state.resolution == "720p" {
				return nil, fmt.Errorf("HDR requires 1080p or 4k")
			}
		}
		if arRaw, hasAR := settingsMap["aspect_ratio"]; hasAR && arRaw != nil {
			if _, ok := arRaw.(string); !ok {
				return nil, fmt.Errorf("settings.aspect_ratio must be a string")
			}
		}
		if durRaw, hasDur := settingsMap["duration"]; hasDur && durRaw != nil {
			dur, err := parseKlingDurationInt(durRaw, kling4MinSeconds, klingDurationLimit(modelName))
			if err != nil {
				return nil, err
			}
			state.duration = &dur
		}
	}

	if preview {
		if err := validateKlingPreview(endpoint, body, state); err != nil {
			return nil, err
		}
		return state, nil
	}
	if state.resolution == "480p" || endpoint == constant.Kling4EndpointDraftToVideo || body["draft_id"] != nil {
		return nil, fmt.Errorf("draft mode requires Kling 4.5 Preview")
	}
	if flash && state.resolution != "720p" {
		return nil, fmt.Errorf("Kling 4.0 Flash requires 720p and at most 20s")
	}
	var contents []any
	var images, voices, videos, elements, baseVideos int
	if contentsRaw, exists := body["contents"]; exists && contentsRaw != nil {
		arr, ok := contentsRaw.([]any)
		if !ok {
			return nil, fmt.Errorf("contents must be an array")
		}
		contents = arr
		for i, item := range contents {
			obj, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("contents[%d] must be an object", i)
			}
			itemType, _ := obj["type"].(string)
			itemType = strings.TrimSpace(itemType)
			if flash && (itemType == "middle_frame" || itemType == "last_frame" || itemType == "voice") {
				return nil, fmt.Errorf("unsupported Flash content type %q", itemType)
			}
			switch itemType {
			case "first_frame", "middle_frame", "last_frame", "refer_image":
				images++
			case "voice":
				voices++
			case "element":
				elements++
			case "feature_video", "base_video":
				videos++
				if itemType == "base_video" {
					baseVideos++
				}
			}
			if isKling4VideoInputType(itemType) {
				u, _ := obj["url"].(string)
				state.videoInputs = append(state.videoInputs, kling4VideoInput{
					Type: itemType,
					URL:  strings.TrimSpace(u),
				})
			}
		}
	}

	if originalAudio && (videos == 0 || voices != 0) {
		return nil, fmt.Errorf("settings.audio=original requires a video and cannot be combined with voice")
	}
	if images > 10 || videos > 5 || baseVideos > 1 || voices > 3 || elements > 7 || images+videos+voices+elements > 15 {
		return nil, fmt.Errorf("too many Kling reference materials")
	}
	switch endpoint {
	case constant.Kling4EndpointTextToVideo:
		prompt, _ := body["prompt"].(string)
		if strings.TrimSpace(prompt) == "" {
			return nil, fmt.Errorf("prompt is required")
		}
	case constant.Kling4EndpointImageToVideo, constant.Kling4EndpointOmniVideo:
		if len(contents) == 0 {
			return nil, fmt.Errorf("contents must be a non-empty array")
		}
	}

	return state, nil
}

func validateKlingPreview(endpoint string, body map[string]any, state *kling4SubmissionState) error {
	if state.hdr || state.resolution != "480p" && state.resolution != "1080p" {
		return fmt.Errorf("Kling 4.5 Preview requires 480p or 1080p SDR")
	}
	settings, _ := body["settings"].(map[string]any)
	switch settings["aspect_ratio"] {
	case nil, "adaptive", "16:9", "9:16", "4:3", "3:4", "1:1", "21:9":
	default:
		return fmt.Errorf("invalid Kling 4.5 aspect ratio")
	}
	if audio := settings["audio"]; audio != nil && audio != "native" {
		return fmt.Errorf("Kling 4.5 Preview generates native audio")
	}
	if endpoint == constant.Kling4EndpointDraftToVideo {
		id, _ := body["draft_id"].(string)
		if id == "" || state.resolution != "1080p" || settings["duration"] != nil || settings["aspect_ratio"] != nil || body["prompt"] != nil || body["contents"] != nil {
			return fmt.Errorf("draft conversion requires draft_id and inherits the draft inputs, duration and aspect ratio")
		}
		return nil
	}
	if _, exists := body["draft_id"]; exists {
		return fmt.Errorf("use draft-to-video for draft_id")
	}
	if endpoint == constant.Kling4EndpointTextToVideo {
		prompt, _ := body["prompt"].(string)
		if strings.TrimSpace(prompt) == "" || body["contents"] != nil {
			return fmt.Errorf("text-to-video requires a prompt without contents")
		}
		return nil
	}
	items, _ := body["contents"].([]any)
	if endpoint != constant.Kling4EndpointImageToVideo || len(items) == 0 {
		return fmt.Errorf("Kling 4.5 image-to-video requires contents")
	}
	first, last, prompts := false, false, 0
	refs := map[string]bool{}
	for _, item := range items {
		obj, _ := item.(map[string]any)
		if obj["type"] == "prompt" {
			prompts++
			continue
		}
		url, _ := obj["url"].(string)
		if strings.TrimSpace(url) == "" {
			return fmt.Errorf("image URL required")
		}
		switch obj["type"] {
		case "first_frame":
			if first {
				return fmt.Errorf("duplicate first frame")
			}
			first = true
		case "last_frame":
			if !first || last {
				return fmt.Errorf("last frame must follow a single first frame")
			}
			last = true
		case "refer_image":
			id, _ := obj["id"].(string)
			if strings.TrimSpace(id) == "" || refs[id] {
				return fmt.Errorf("each reference image requires a unique id")
			}
			refs[id] = true
		default:
			return fmt.Errorf("unsupported Kling 4.5 content type")
		}
	}
	if prompts > 1 || first == (len(refs) > 0) || len(refs) > 9 {
		return fmt.Errorf("provide a first frame with optional last frame or up to 9 reference images")
	}
	return nil
}

func (a *TaskAdaptor) prepareDraft(c *gin.Context, info *relaycommon.RelayInfo, state *kling4SubmissionState, body map[string]any, upstream string, native bool) *taskdto.TaskError {
	id, _ := body["draft_id"].(string)
	vendorID, seconds, err := taskcommon.ResolveKlingDraft(c, info, upstream, id)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_draft", 400)
	}
	body["draft_id"] = vendorID
	a.apiKey = info.ApiKey
	state.native, state.builtBody, state.draftSeconds = native, body, seconds
	a.kling4 = state
	info.Action = constant.TaskActionGenerate
	return nil
}

func readRawJSONBody(c *gin.Context) ([]byte, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.ValidBytes(trimmed) {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	return body, nil
}

func (a *TaskAdaptor) validateKling4Native(c *gin.Context, info *relaycommon.RelayInfo, endpoint, pathModel string) *taskdto.TaskError {
	pathModel = strings.TrimSpace(pathModel)
	if pathModel == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("model is required"), "invalid_request", http.StatusBadRequest)
	}
	info.OriginModelName = pathModel
	upstreamModel, err := resolveMappedUpstreamModel(c, info, pathModel)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
	}
	if !isKling4Model(upstreamModel) && !isKling4Model(pathModel) {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("model %q does not support Kling 4.0 endpoints; use %s", pathModel, kling4ModelName),
			"invalid_model",
			http.StatusBadRequest,
		)
	}

	rawBody, err := readRawJSONBody(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	var parsed map[string]any
	if err := common.Unmarshal(rawBody, &parsed); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	state, err := inspectKling4Body(endpoint, parsed, upstreamModel)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if endpoint == constant.Kling4EndpointDraftToVideo {
		return a.prepareDraft(c, info, state, parsed, upstreamModel, true)
	}
	state.native = true
	state.rawBody = append([]byte(nil), rawBody...)
	a.kling4 = state
	info.Action = kling4ActionForEndpoint(endpoint)
	return nil
}

func parseHostKling4RawInput(c *gin.Context) (map[string]any, string, error) {
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/form-data") {
		mf, err := common.ParseMultipartFormReusable(c)
		if err != nil {
			return nil, "", fmt.Errorf("invalid multipart form: %w", err)
		}
		defer mf.RemoveAll()
		reqMap := make(map[string]any, len(mf.Value))
		for key, values := range mf.Value {
			if key == "images" {
				imgs := make([]any, 0, len(values))
				for _, v := range values {
					imgs = append(imgs, v)
				}
				reqMap["images"] = imgs
				continue
			}
			if len(values) > 1 {
				return nil, "", fmt.Errorf("%s must be provided once", key)
			}
			if len(values) == 1 {
				reqMap[key] = values[0]
			}
		}
		var uploadedFileBase64 string
		for field, files := range mf.File {
			if field != "input_reference" {
				return nil, "", fmt.Errorf("unexpected file field: %s", field)
			}
			if len(files) > 1 {
				return nil, "", fmt.Errorf("input_reference must be provided once")
			}
			if len(files) == 1 {
				fh := files[0]
				if fh.Size > kling4MaxUploadBytes {
					return nil, "", fmt.Errorf("input_reference exceeds maximum size of %d bytes", kling4MaxUploadBytes)
				}
				f, err := fh.Open()
				if err != nil {
					return nil, "", fmt.Errorf("failed to open input_reference: %w", err)
				}
				data, readErr := io.ReadAll(io.LimitReader(f, kling4MaxUploadBytes+1))
				_ = f.Close()
				if readErr != nil {
					return nil, "", fmt.Errorf("failed to read input_reference: %w", readErr)
				}
				if len(data) > kling4MaxUploadBytes {
					return nil, "", fmt.Errorf("input_reference exceeds maximum size of %d bytes", kling4MaxUploadBytes)
				}
				uploadedFileBase64 = base64.StdEncoding.EncodeToString(data)
			}
		}
		return reqMap, uploadedFileBase64, nil
	}

	rawBody, err := readRawJSONBody(c)
	if err != nil {
		return nil, "", err
	}
	var reqMap map[string]any
	if err := common.Unmarshal(rawBody, &reqMap); err != nil {
		return nil, "", err
	}
	return reqMap, "", nil
}

func extractMetadataObject(raw any) (map[string]any, error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	switch v := raw.(type) {
	case map[string]any:
		cloned := make(map[string]any, len(v))
		for k, val := range v {
			cloned[k] = val
		}
		return cloned, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return map[string]any{}, nil
		}
		if !strings.HasPrefix(trimmed, "{") {
			return nil, fmt.Errorf("metadata must be a JSON object")
		}
		var parsed map[string]any
		if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil || parsed == nil {
			return nil, fmt.Errorf("metadata must be a JSON object")
		}
		return parsed, nil
	default:
		return nil, fmt.Errorf("metadata must be an object")
	}
}

func (a *TaskAdaptor) validateKling4HostProtocol(c *gin.Context, info *relaycommon.RelayInfo, reqMap map[string]any, uploadedFileBase64, upstreamModel string) *taskdto.TaskError {
	metadata, err := extractMetadataObject(reqMap["metadata"])
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}

	// Accept Kling JSON directly alongside the public model name. Normalize
	// into the same path as existing metadata clients before choosing an
	// endpoint, so validation, outbound fields and metering see one body.
	for _, key := range []string{"contents", "settings", "options", "draft_id"} {
		value, exists := reqMap[key]
		if !exists {
			continue
		}
		if _, duplicate := metadata[key]; duplicate {
			return service.TaskErrorWrapperLocal(fmt.Errorf("use either %s or metadata.%s", key, key), "invalid_request", http.StatusBadRequest)
		}
		if raw, ok := value.(string); ok && key != "draft_id" && c.ContentType() == "multipart/form-data" {
			if err := common.UnmarshalJsonStr(raw, &value); err != nil {
				return service.TaskErrorWrapperLocal(fmt.Errorf("invalid JSON for %s", key), "invalid_request", http.StatusBadRequest)
			}
		}
		if value == nil {
			return service.TaskErrorWrapperLocal(fmt.Errorf("%s cannot be null", key), "invalid_request", http.StatusBadRequest)
		}
		metadata[key] = value
	}

	// Validate every supplied duration field strictly before building the body
	// so invalid values in seconds, duration, or metadata cannot slip through.
	preview := strings.EqualFold(upstreamModel, constant.Kling45Preview)
	limit := klingDurationLimit(upstreamModel)
	var derivedDuration *int
	if rawDur, exists := reqMap["duration"]; exists && rawDur != nil {
		dur, err := parseKlingDurationInt(rawDur, kling4MinSeconds, limit)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_duration", http.StatusBadRequest)
		}
		derivedDuration = &dur
	}
	if rawSec, exists := reqMap["seconds"]; exists && rawSec != nil {
		dur, err := parseKlingDurationInt(rawSec, kling4MinSeconds, limit)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_duration", http.StatusBadRequest)
		}
		derivedDuration = &dur
	}
	if rawMetaDur, exists := metadata["duration"]; exists && rawMetaDur != nil {
		dur, err := parseKlingDurationInt(rawMetaDur, kling4MinSeconds, limit)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_duration", http.StatusBadRequest)
		}
		derivedDuration = &dur
	}

	prompt, _ := reqMap["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		prompt = ""
	}

	var images []string
	if rawImages, ok := reqMap["images"].([]any); ok {
		for _, item := range rawImages {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				images = append(images, strings.TrimSpace(s))
			}
		}
	}

	firstFrame := uploadedFileBase64
	if firstFrame == "" {
		if s, _ := reqMap["input_reference"].(string); strings.TrimSpace(s) != "" {
			firstFrame = strings.TrimSpace(s)
		}
	}
	if firstFrame == "" {
		if s, _ := reqMap["image"].(string); strings.TrimSpace(s) != "" {
			firstFrame = strings.TrimSpace(s)
		}
	}
	if firstFrame == "" && len(images) > 0 {
		firstFrame = images[0]
	}
	if firstFrame == "" {
		if s, _ := metadata["image"].(string); strings.TrimSpace(s) != "" {
			firstFrame = strings.TrimSpace(s)
		}
	}

	lastFrame := ""
	if s, _ := metadata["image_tail"].(string); strings.TrimSpace(s) != "" {
		lastFrame = strings.TrimSpace(s)
	}
	if lastFrame == "" && len(images) >= 2 {
		lastFrame = images[1]
	}

	var explicitContents []any
	hasExplicitContents := false
	hasOmniContent := false
	hasFrameContent := false
	if rawContents, exists := metadata["contents"]; exists && rawContents != nil {
		arr, ok := rawContents.([]any)
		if !ok {
			return service.TaskErrorWrapperLocal(fmt.Errorf("metadata.contents must be an array"), "invalid_request", http.StatusBadRequest)
		}
		if _, official := reqMap["contents"]; official && (firstFrame != "" || lastFrame != "") {
			return service.TaskErrorWrapperLocal(fmt.Errorf("use either contents or image fields"), "invalid_request", http.StatusBadRequest)
		}
		hasExplicitContents = true
		explicitContents = make([]any, len(arr))
		copy(explicitContents, arr)
		for i, item := range explicitContents {
			obj, ok := item.(map[string]any)
			if !ok {
				return service.TaskErrorWrapperLocal(fmt.Errorf("metadata.contents[%d] must be an object", i), "invalid_request", http.StatusBadRequest)
			}
			itemType, _ := obj["type"].(string)
			itemType = strings.TrimSpace(itemType)
			if isKling4OmniContentType(itemType) {
				hasOmniContent = true
			}
			if itemType == "first_frame" || itemType == "middle_frame" || itemType == "last_frame" {
				hasFrameContent = true
			}
		}
	}

	endpoint := constant.Kling4EndpointTextToVideo
	if _, draft := metadata["draft_id"]; draft {
		if prompt != "" || firstFrame != "" || lastFrame != "" || hasExplicitContents || reqMap["size"] != nil || reqMap["aspect_ratio"] != nil {
			return service.TaskErrorWrapperLocal(fmt.Errorf("draft conversion cannot change inputs"), "invalid_request", 400)
		}
		endpoint = constant.Kling4EndpointDraftToVideo
	} else if preview && hasExplicitContents {
		endpoint = constant.Kling4EndpointImageToVideo
	} else if hasOmniContent || hasExplicitContents && !hasFrameContent {
		endpoint = constant.Kling4EndpointOmniVideo
	} else if firstFrame != "" || lastFrame != "" || hasFrameContent {
		endpoint = constant.Kling4EndpointImageToVideo
	}

	settings := map[string]any{}
	if sizeRaw, exists := reqMap["size"]; exists && sizeRaw != nil {
		sizeStr, ok := sizeRaw.(string)
		if !ok {
			return service.TaskErrorWrapperLocal(fmt.Errorf("size must be WIDTHxHEIGHT, such as 1280x720"), "invalid_size", http.StatusBadRequest)
		}
		sizeStr = strings.TrimSpace(sizeStr)
		if sizeStr != "" {
			w, h, err := parseKling4Size(sizeStr)
			if err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_size", http.StatusBadRequest)
			}
			if math.Min(w, h) >= 2160 || w*h >= 3840*2160 {
				settings["resolution"] = "4k"
			} else if preview && math.Min(w, h) == 480 {
				settings["resolution"] = "480p"
			} else if math.Min(w, h) < 900 {
				settings["resolution"] = "720p"
			} else {
				settings["resolution"] = "1080p"
			}
			// Kling 4.0 image-to-video does not accept aspect_ratio.
			if endpoint != constant.Kling4EndpointImageToVideo {
				settings["aspect_ratio"] = nearestKling4AspectRatio(w, h)
			}
		}
	}
	for _, k := range []string{"resolution", "dynamic_range", "audio"} {
		if val, ok := reqMap[k]; ok {
			settings[k] = val
		}
		if val, ok := metadata[k]; ok {
			settings[k] = val
		}
	}
	if preview {
		if ratio, ok := reqMap["aspect_ratio"]; ok {
			settings["aspect_ratio"] = ratio
		}
	}
	if derivedDuration != nil {
		settings["duration"] = *derivedDuration
	}

	if metaSettingsRaw, exists := metadata["settings"]; exists && metaSettingsRaw != nil {
		metaSettings, ok := metaSettingsRaw.(map[string]any)
		if !ok {
			return service.TaskErrorWrapperLocal(fmt.Errorf("metadata.settings must be an object"), "invalid_request", http.StatusBadRequest)
		}
		_, official := reqMap["settings"]
		for k, v := range metaSettings {
			if _, exists := settings[k]; official && exists {
				return service.TaskErrorWrapperLocal(fmt.Errorf("settings.%s conflicts with another parameter", k), "invalid_request", http.StatusBadRequest)
			}
			if k == "duration" {
				if v == nil {
					delete(settings, k)
					continue
				}
				dur, err := parseKlingDurationInt(v, kling4MinSeconds, limit)
				if err != nil {
					return service.TaskErrorWrapperLocal(err, "invalid_duration", http.StatusBadRequest)
				}
				settings[k] = dur
				continue
			}
			settings[k] = v
		}
	}

	body := map[string]any{}
	if hasExplicitContents {
		if prompt != "" {
			hasPromptItem := false
			for _, item := range explicitContents {
				if obj, ok := item.(map[string]any); ok && obj["type"] == "prompt" {
					if _, official := reqMap["contents"]; official && obj["text"] != prompt {
						return service.TaskErrorWrapperLocal(fmt.Errorf("prompt conflicts with contents prompt"), "invalid_request", http.StatusBadRequest)
					}
					hasPromptItem = true
					break
				}
			}
			if !hasPromptItem {
				explicitContents = append([]any{map[string]any{"type": "prompt", "text": prompt}}, explicitContents...)
			}
		}
		body["contents"] = explicitContents
	} else if endpoint == constant.Kling4EndpointTextToVideo {
		if prompt != "" {
			body["prompt"] = prompt
		}
	} else if endpoint != constant.Kling4EndpointDraftToVideo {
		contents := make([]any, 0, 3)
		if prompt != "" {
			contents = append(contents, map[string]any{"type": "prompt", "text": prompt})
		}
		if firstFrame != "" {
			contents = append(contents, map[string]any{"type": "first_frame", "url": firstFrame})
		}
		if lastFrame != "" {
			contents = append(contents, map[string]any{"type": "last_frame", "url": lastFrame})
		}
		body["contents"] = contents
	}

	if len(settings) > 0 {
		body["settings"] = settings
	}

	for k, v := range metadata {
		switch k {
		case "resolution", "dynamic_range", "audio", "mode", "duration", "image", "image_tail", "model", "model_name", "vendorBody", "settings", "contents":
			continue
		default:
			body[k] = v
		}
	}

	state, err := inspectKling4Body(endpoint, body, upstreamModel)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if endpoint == constant.Kling4EndpointDraftToVideo {
		return a.prepareDraft(c, info, state, body, upstreamModel, false)
	}
	state.native = false
	state.builtBody = body
	a.kling4 = state
	info.Action = kling4ActionForEndpoint(endpoint)
	if modelStr, _ := reqMap["model"].(string); strings.TrimSpace(modelStr) != "" {
		info.OriginModelName = strings.TrimSpace(modelStr)
	}
	return nil
}

// EstimateVideoPerSecondBilling extracts Kling 4.0 resolution, output duration,
// and reference video inputs for NovaMaaS video_per_second pre-consume billing.
func (a *TaskAdaptor) EstimateVideoPerSecondBilling(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	snapshot *billing_setting.VideoPricingSnapshot,
) (*relaycommon.VideoPerSecondEstimate, *taskdto.TaskError) {
	if a.kling4 == nil {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second billing on Kling channel requires a Kling 4.0 model"),
			"unsupported_video_billing_model",
			http.StatusBadRequest,
		)
	}
	sentResolution, ok := billing_setting.NormalizeVideoResolution(a.kling4.resolution)
	if !ok {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("invalid Kling 4.0 resolution %q for video_per_second billing", a.kling4.resolution),
			"invalid_resolution",
			http.StatusBadRequest,
		)
	}
	if a.kling4.hdr && sentResolution == "4K" {
		sentResolution = "4K HDR"
	}
	if _, rateOK := snapshot.RateForResolution(sentResolution); !rateOK {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("video_per_second pricing is not configured for model %q at resolution %s", snapshot.ModelName, sentResolution),
			"video_pricing_resolution_not_configured",
			http.StatusBadRequest,
		)
	}

	est := &relaycommon.VideoPerSecondEstimate{
		SentResolution:      sentResolution,
		InputDurationSource: "none",
	}
	if a.kling4.duration == nil {
		est.OutputAutoDuration = true
		est.PreConsumeOutputSeconds = float64(klingDurationLimit(info.UpstreamModelName))
	} else {
		dur := float64(*a.kling4.duration)
		est.RequestedOutputSeconds = dur
		est.PreConsumeOutputSeconds = dur
	}

	if len(a.kling4.videoInputs) == 0 {
		return est, nil
	}
	est.HasInputVideo = true
	est.InputVideoCount = len(a.kling4.videoInputs)
	if !snapshot.HasPositiveInputVideoRate() {
		est.InputDurationSource = "input_price_zero"
		return est, nil
	}

	var (
		probedTotal     float64
		preConsumeTotal float64
		hasProbed       bool
		hasElement      bool
	)
	for i, input := range a.kling4.videoInputs {
		if input.Type == "element" {
			hasElement = true
			preConsumeTotal += float64(kling4MaxSeconds)
			continue
		}
		if input.URL == "" {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("input video[%d] (%s) URL is empty", i, input.Type),
				"invalid_input_video",
				http.StatusBadRequest,
			)
		}
		probeInfo, err := service.ProbeVideoURL(c.Request.Context(), input.URL, service.VideoProbeOptions{})
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(
				fmt.Errorf("failed to inspect input video[%d] (%s) duration: %w", i, input.Type, err),
				"invalid_input_video",
				http.StatusBadRequest,
			)
		}
		hasProbed = true
		probedTotal += probeInfo.DurationSeconds
		preConsumeTotal += probeInfo.DurationSeconds
	}

	if preConsumeTotal > float64(relaycommon.MaxTaskDurationSeconds) {
		return nil, service.TaskErrorWrapperLocal(
			fmt.Errorf("total input reference video duration %.2fs exceeds maximum allowed %ds", preConsumeTotal, relaycommon.MaxTaskDurationSeconds),
			"input_video_duration_exceeded",
			http.StatusBadRequest,
		)
	}
	est.ProbedInputVideoSeconds = probedTotal
	est.PreConsumeInputSeconds = preConsumeTotal
	switch {
	case hasProbed && hasElement:
		est.InputDurationSource = "mixed_probe_and_element_reserve"
	case hasElement:
		est.InputDurationSource = "element_conservative_reserve"
	default:
		est.InputDurationSource = "probed_input_media"
	}
	return est, nil
}

func selectKling4Entry(rawData json.RawMessage, upstreamTaskID string) (*kling4TaskEntry, bool, error) {
	trimmed := bytes.TrimSpace(rawData)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	if trimmed[0] == '[' {
		var entries []kling4TaskEntry
		if err := common.Unmarshal(trimmed, &entries); err != nil {
			return nil, false, err
		}
		if len(entries) == 0 {
			return nil, false, nil
		}
		if upstreamTaskID != "" {
			for i := range entries {
				if entries[i].ID == upstreamTaskID {
					return &entries[i], true, nil
				}
			}
			return nil, false, nil
		}
		return &entries[0], true, nil
	}
	var entry kling4TaskEntry
	if err := common.Unmarshal(trimmed, &entry); err != nil {
		return nil, false, err
	}
	if upstreamTaskID != "" && entry.ID != upstreamTaskID {
		return nil, false, nil
	}
	return &entry, true, nil
}

func firstKling4Video(outputs []kling4Output) (*kling4Output, bool) {
	for i := range outputs {
		if strings.EqualFold(strings.TrimSpace(outputs[i].Type), "video") {
			return &outputs[i], true
		}
	}
	return nil, false
}

// ParseTaskResultForTask parses a polling response while preferring the Kling 4.0
// entry matching upstreamTaskID when GET /tasks returns multiple entries.
func (a *TaskAdaptor) ParseTaskResultForTask(upstreamTaskID string, respBody []byte) (*relaycommon.TaskInfo, error) {
	if !IsKling4ReplyBytes(respBody) {
		return a.ParseTaskResult(respBody)
	}
	return parseKling4TaskResult(upstreamTaskID, respBody)
}

func parseKling4TaskResult(upstreamTaskID string, respBody []byte) (*relaycommon.TaskInfo, error) {
	var env kling4Envelope
	if err := common.Unmarshal(respBody, &env); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal kling 4.0 response body")
	}
	entry, found, err := selectKling4Entry(env.Data, upstreamTaskID)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal kling 4.0 task entry")
	}
	if !found || entry == nil {
		return nil, fmt.Errorf("kling 4.0 response contains no task entry")
	}

	taskInfo := &relaycommon.TaskInfo{
		Code:   env.Code,
		TaskID: entry.ID,
		Reason: entry.Message,
	}
	switch entry.Status {
	case "submitted":
		taskInfo.Status = model.TaskStatusSubmitted
	case "processing":
		taskInfo.Status = model.TaskStatusInProgress
	case "succeeded":
		taskInfo.Status = model.TaskStatusSuccess
		vu := &relaycommon.TaskVideoUsage{}
		if video, ok := firstKling4Video(entry.Outputs); ok {
			taskInfo.Url = strings.TrimSpace(video.URL)
			vu.RawOutputURL = taskInfo.Url
			if video.ID != "" && (video.ExpiresAt > 0 || strings.EqualFold(video.Resolution, "480p")) {
				vu.Draft = &relaycommon.VideoDraft{ID: video.ID, ExpiresAt: video.ExpiresAt}
			}
			if video.Resolution != "" {
				vu.Resolution = strings.ToUpper(kling4NormalizedResolution(video.Resolution))
				vu.Unverified = vu.Resolution == ""
			}
			if video.DynamicRange != "" {
				vu.HDR = common.GetPointer(video.DynamicRange == "hdr")
				if video.DynamicRange != "hdr" && video.DynamicRange != "sdr" {
					vu.Unverified = true
				}
			}
			if video.Duration.Present && !math.IsNaN(video.Duration.Value) && !math.IsInf(video.Duration.Value, 0) && video.Duration.Value > 0 {
				vu.OutputVideoSeconds = math.Min(video.Duration.Value, float64(relaycommon.MaxTaskDurationSeconds))
				vu.HasOutputDuration = true
			}
		}
		if entry.Usage != nil && entry.Usage.InputDuration.Present &&
			!math.IsNaN(entry.Usage.InputDuration.Value) && !math.IsInf(entry.Usage.InputDuration.Value, 0) &&
			entry.Usage.InputDuration.Value >= 0 {
			vu.InputVideoSeconds = math.Min(entry.Usage.InputDuration.Value, float64(relaycommon.MaxTaskDurationSeconds))
			vu.HasInputDuration = true
		}
		// File duration and billed output duration can differ. Keep the old
		// physical fields intact for historical video_per_second orders.
		if entry.Usage != nil && entry.Usage.OutputDuration.Present {
			output := entry.Usage.OutputDuration.Value
			input := entry.Usage.InputDuration.Value
			if !(output >= kling4MinSeconds && output <= constant.Kling45MaxSeconds && input >= 0 && input <= kling4MaxSeconds) {
				vu.Unverified = true
			} else {
				vu.BillableOutputSeconds = output
				vu.BilledSeconds = output
				if input > 0 {
					vu.BilledSeconds += math.Max(input, output)
				}
			}
		}
		if vu.HasOutputDuration || vu.HasInputDuration || vu.RawOutputURL != "" {
			taskInfo.VideoUsage = vu
		}
		// Do NOT populate CompletionTokens/TotalTokens from Kling 4.0 billing
		// list_price (currency) or unit deductions (resource-package credits);
		// Kling 4.0 settles via video_per_second physical durations or fixed pricing.
	case "failed":
		taskInfo.Status = model.TaskStatusFailure
	default:
		return nil, fmt.Errorf("unknown task status: %s", entry.Status)
	}
	return taskInfo, nil
}

func convertKling4ToOpenAIVideo(originTask *model.Task) ([]byte, error) {
	var env kling4Envelope
	if err := common.Unmarshal(originTask.Data, &env); err != nil {
		return nil, errors.Wrap(err, "unmarshal kling 4.0 task data failed")
	}
	entry, _, err := selectKling4Entry(env.Data, originTask.GetUpstreamTaskID())
	if err != nil {
		return nil, errors.Wrap(err, "unmarshal kling 4.0 task entry failed")
	}

	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = originTask.TaskID
	openAIVideo.Model = originTask.Properties.OriginModelName
	if originTask.PrivateData.Draft != nil {
		openAIVideo.SetMetadata("draft_id", originTask.TaskID)
	}
	openAIVideo.Status = originTask.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(originTask.Progress)

	if entry != nil {
		openAIVideo.CreatedAt = entry.CreateTime
		openAIVideo.CompletedAt = entry.UpdateTime
		if video, ok := firstKling4Video(entry.Outputs); ok {
			if strings.TrimSpace(video.URL) != "" {
				openAIVideo.SetMetadata("url", strings.TrimSpace(video.URL))
			}
			if video.Duration.Raw != "" {
				openAIVideo.Seconds = video.Duration.Raw
			}
		}
	}
	if openAIVideo.CreatedAt == 0 {
		openAIVideo.CreatedAt = originTask.CreatedAt
	}
	if openAIVideo.CompletedAt == 0 && (originTask.Status == model.TaskStatusSuccess || originTask.Status == model.TaskStatusFailure) {
		openAIVideo.CompletedAt = originTask.UpdatedAt
	}

	if env.Code != 0 && env.Message != "" {
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: env.Message,
			Code:    fmt.Sprintf("%d", env.Code),
		}
	}
	if (entry != nil && entry.Status == "failed") || originTask.Status == model.TaskStatusFailure {
		msg := originTask.FailReason
		if entry != nil && strings.TrimSpace(entry.Message) != "" {
			msg = entry.Message
		}
		openAIVideo.Error = &dto.OpenAIVideoError{
			Message: msg,
		}
	}
	return common.Marshal(openAIVideo)
}

func mapTaskStatusToKling4(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusInProgress:
		return "processing"
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	default:
		return "submitted"
	}
}

func buildKling4NativeEntry(task *model.Task) (map[string]any, int, string, string) {
	code := 0
	message := ""
	requestID := ""
	createTime := task.CreatedAt * 1000
	updateTime := task.UpdatedAt * 1000
	if updateTime == 0 {
		updateTime = createTime
	}

	entry := map[string]any{
		"id":          task.TaskID,
		"status":      mapTaskStatusToKling4(task.Status),
		"create_time": createTime,
		"update_time": updateTime,
	}
	if task.Status == model.TaskStatusFailure && task.FailReason != "" {
		entry["message"] = task.FailReason
	}

	if IsKling4ReplyBytes(task.Data) {
		var env map[string]any
		if err := common.Unmarshal(task.Data, &env); err == nil && env != nil {
			if cVal, ok := env["code"].(float64); ok {
				code = int(cVal)
			}
			if mVal, ok := env["message"].(string); ok {
				message = mVal
			}
			if rVal, ok := env["request_id"].(string); ok {
				requestID = rVal
			}
			upstreamID := task.GetUpstreamTaskID()
			var matched map[string]any
			switch d := env["data"].(type) {
			case []any:
				for _, item := range d {
					m, _ := item.(map[string]any)
					if id, _ := m["id"].(string); id != "" && id == upstreamID {
						matched = m
						break
					}
				}
			case map[string]any:
				if id, _ := d["id"].(string); id != "" && id == upstreamID {
					matched = d
				}
			}
			if matched != nil {
				merged := make(map[string]any, len(matched)+3)
				merged["status"] = mapTaskStatusToKling4(task.Status)
				merged["create_time"] = createTime
				merged["update_time"] = updateTime
				for k, v := range matched {
					merged[k] = v
				}
				merged["id"] = task.TaskID
				if task.Status == model.TaskStatusFailure {
					if st, _ := merged["status"].(string); st != "failed" {
						merged["status"] = "failed"
						merged["message"] = task.FailReason
						merged["update_time"] = updateTime
					}
				}
				entry = merged
			}
		}
	}

	return entry, code, message, requestID
}

// BuildKling4NativeTaskResponse renders one or more tasks in Kling 4.0's native
// GET /tasks envelope ({code, message, request_id, data: [...]}) while keeping
// private upstream task IDs hidden behind each task's public ID.
func BuildKling4NativeTaskResponse(tasks []*model.Task, fallbackRequestID string) ([]byte, error) {
	entries := make([]map[string]any, 0, len(tasks))
	code := 0
	message := ""
	requestID := ""
	for i, task := range tasks {
		entry, c, m, r := buildKling4NativeEntry(task)
		if i == 0 && len(tasks) == 1 {
			code = c
			message = m
			requestID = r
		}
		entries = append(entries, entry)
	}
	if requestID == "" {
		requestID = fallbackRequestID
	}
	return common.Marshal(map[string]any{
		"code":       code,
		"message":    message,
		"request_id": requestID,
		"data":       entries,
	})
}

func patchKling4CreateResponse(responseBody []byte, publicTaskID string) ([]byte, error) {
	return sjson.SetBytes(responseBody, "data.id", publicTaskID)
}

// MediaReservation uses the official 4.0 duration cap for all reference
// videos combined. Never interpret provider credits or list_price as seconds.
func (a *TaskAdaptor) MediaReservation(_ *gin.Context, info *relaycommon.RelayInfo, p billing_setting.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
	preview := info.UpstreamModelName == constant.Kling45Preview
	if a.kling4 == nil || !isKling4Model(info.UpstreamModelName) || p.Mode != billing_setting.MediaBilled && !(preview && p.Mode == billing_setting.MediaOutput) {
		return empty, fmt.Errorf("unsupported Kling video pricing mode")
	}
	var raw map[string]any
	if err := common.Unmarshal(body, &raw); err != nil {
		return empty, err
	}
	sent, err := inspectKling4Body(a.kling4.endpoint, raw, info.UpstreamModelName)
	if err != nil {
		return empty, err
	}
	for _, item := range sent.videoInputs {
		if item.Type == "element" || item.URL == "" {
			return empty, fmt.Errorf("cannot verify reference video type")
		}
	}
	if sent.endpoint == constant.Kling4EndpointDraftToVideo {
		if a.kling4.draftSeconds <= 0 || raw["draft_id"] != a.kling4.builtBody["draft_id"] {
			return empty, fmt.Errorf("unverified draft")
		}
		return relaycommon.MediaUsage{Resolution: "1080P", Audio: common.GetPointer(true), HDR: &sent.hdr, Reference: common.GetPointer(false), OutputSeconds: a.kling4.draftSeconds, BilledSeconds: a.kling4.draftSeconds}, nil
	}
	limit := klingDurationLimit(info.UpstreamModelName)
	out := limit
	if sent.duration != nil {
		out = *sent.duration
	}
	reference := len(sent.videoInputs) > 0
	seconds := out
	if reference {
		seconds += limit
	}
	return relaycommon.MediaUsage{Resolution: strings.ToUpper(sent.resolution), Reference: &reference, HDR: &sent.hdr, Audio: common.GetPointer(true), OutputSeconds: float64(out), BilledSeconds: float64(seconds)}, nil
}
