package bgwhcm

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

const (
	ChannelName                = "bgwhcm"
	wan3PrimeModel             = "wan3.0-video-prime"
	MaxPromptRunes             = 20000
	MaxReferenceImages         = 10
	MaxReferenceAudios         = 5
	MaxReferenceVideos         = 5
	MaxReferenceVideoSeconds   = 15
	MaxTotalMedia              = 20
	maxHappyWanReferenceImages = 50
	maxHappyWanReferenceVideos = 10
	maxHappyWanReferenceAudios = 10
	maxHappyWanTotalMedia      = maxHappyWanReferenceImages + maxHappyWanReferenceVideos + maxHappyWanReferenceAudios
	MaxResponseBodyBytes       = 4 << 20
)

var ModelList = []string{
	"wan3.0-video-480p",
	"wan3.0-video-720p",
	"wan3.0-video-1080p",
	"happywan",
	"happywan-prime",
}

var modelResolutionTier = map[string]string{
	"wan3.0-video-480p":  "480P",
	"wan3.0-video-720p":  "720P",
	"wan3.0-video-1080p": "1080P",
}

func ResolutionTierForModel(modelName string) (string, bool) {
	tier, ok := modelResolutionTier[modelName]
	return tier, ok
}

func wan3PrimeResolutionTier(modelName string) (string, bool) {
	if modelName == wan3PrimeModel {
		return "", true
	}
	tier, base, sep, ok := billing_setting.InferResolutionFromModelName(modelName)
	if ok && base == wan3PrimeModel && sep == "-" {
		return tier, true
	}
	return "", false
}

// JobRequest is the outbound whitelist payload sent to POST /api/portal/jobs.
type JobRequest struct {
	Model      string  `json:"model,omitempty"`
	ID         string  `json:"id"`
	Prompt     string  `json:"prompt,omitempty"`
	Copies     int     `json:"copies"`
	Resolution string  `json:"resolution"`
	Ratio      string  `json:"ratio,omitempty"`
	Duration   int     `json:"duration"`
	Audio      *bool   `json:"audio,omitempty"`
	Seed       *int    `json:"seed,omitempty"`
	Moderation *bool   `json:"moderation,omitempty"`
	Media      []Media `json:"media,omitempty"`
}

type Media struct {
	Kind string `json:"kind"`
	Role string `json:"role,omitempty"`
	URL  string `json:"url"`
}

type JobTask struct {
	InputSeconds *float64 `json:"input_video_duration,omitempty"`
	Index        int      `json:"index"`
	Status       string   `json:"status"`
	Progress     *int     `json:"progress,omitempty"`
	Seconds      float64  `json:"seconds,omitempty"`
	GenSeconds   float64  `json:"gen_seconds,omitempty"`
	VideoURL     string   `json:"video_url,omitempty"`
	DownloadURL  string   `json:"download_url,omitempty"`
	LastFrameURL string   `json:"last_frame_url,omitempty"`
	ExpiresAt    string   `json:"expires_at,omitempty"`
	Error        any      `json:"error,omitempty"`
	ErrorCode    string   `json:"error_code,omitempty"`
	Message      string   `json:"message,omitempty"`
}

// JobResponse intentionally omits supplier balance/cost/refund/account fields.
type JobResponse struct {
	DynamicRange string    `json:"dynamic_range,omitempty"`
	OutputFormat string    `json:"output_format,omitempty"`
	FPS          int       `json:"fps,omitempty"`
	Model        string    `json:"model,omitempty"`
	ID           string    `json:"id"`
	JobID        string    `json:"job_id,omitempty"`
	Status       string    `json:"status,omitempty"`
	Progress     *int      `json:"progress,omitempty"`
	Copies       int       `json:"copies,omitempty"`
	Tasks        []JobTask `json:"tasks,omitempty"`
	Error        any       `json:"error,omitempty"`
	Code         string    `json:"code,omitempty"`
	Message      string    `json:"message,omitempty"`
	Prompt       string    `json:"prompt,omitempty"`
	Resolution   string    `json:"resolution,omitempty"`
	Ratio        string    `json:"ratio,omitempty"`
	Duration     int       `json:"duration,omitempty"`
}

// SanitizedTaskData is the strict whitelist persisted into Task.Data.
type SanitizedTaskData struct {
	InputVideoDuration *float64 `json:"input_video_duration,omitempty"`
	DynamicRange       string   `json:"dynamic_range,omitempty"`
	OutputFormat       string   `json:"output_format,omitempty"`
	FPS                int      `json:"fps,omitempty"`
	Ratio              string   `json:"ratio,omitempty"`
	ID                 string   `json:"id"`
	Status             string   `json:"status"`
	Progress           int      `json:"progress"`
	VideoURL           string   `json:"video_url,omitempty"`
	DownloadPath       string   `json:"download_path,omitempty"`
	LastFrameURL       string   `json:"last_frame_url,omitempty"`
	ExpiresAt          string   `json:"expires_at,omitempty"`
	ErrorCode          string   `json:"error_code,omitempty"`
	Error              string   `json:"error,omitempty"`
	ReconcilePending   bool     `json:"reconcile_pending,omitempty"`

	OutputVideoDuration float64 `json:"output_video_duration,omitempty"`
	Resolution          string  `json:"resolution,omitempty"`
}

func IsDataURI(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:")
}

func validateBase64MediaDataURI(raw, kind string) error {
	trimmed := strings.TrimSpace(raw)
	metadata, encoded, ok := strings.Cut(trimmed, ",")
	lowerMeta := strings.ToLower(strings.TrimSpace(metadata))
	if !ok || !strings.HasPrefix(lowerMeta, "data:") || !strings.HasSuffix(lowerMeta, ";base64") {
		return fmt.Errorf("media data URI must use base64 encoding")
	}
	contentType := strings.TrimSpace(strings.TrimSuffix(lowerMeta[5:], ";base64"))
	if !strings.HasPrefix(contentType, kind+"/") {
		return fmt.Errorf("media data URI must contain %s media", kind)
	}
	if strings.TrimSpace(encoded) == "" {
		return fmt.Errorf("media data URI payload must not be empty")
	}
	return nil
}

func ValidatePublicMediaURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("media url is required")
	}
	lower := strings.ToLower(trimmed)
	for _, blocked := range []struct {
		prefix string
		label  string
	}{
		{"data:", "base64/data URI"},
		{"oss://", "private oss://"},
		{"asset://", "asset://"},
	} {
		if strings.HasPrefix(lower, blocked.prefix) {
			return fmt.Errorf("%s media input is not supported by BGWHCM; provide a public http(s) URL", blocked.label)
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid media url")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("media url must use http or https scheme")
	}
	if parsed.User != nil {
		return fmt.Errorf("media url must not include credentials")
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return fmt.Errorf("media url host is required")
	}
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
		strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return fmt.Errorf("media url must be publicly accessible")
	}
	if ip := net.ParseIP(host); ip != nil &&
		(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() || common.IsPrivateIP(ip)) {
		return fmt.Errorf("media url must not target private or local addresses")
	}
	return nil
}

func ValidateRelativeDownloadPath(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n\\@?#") ||
		!strings.HasPrefix(trimmed, "/api/portal/tasks/") ||
		strings.Contains(trimmed, "..") || strings.HasPrefix(trimmed, "//") {
		return "", false
	}
	cleaned := path.Clean(trimmed)
	if !strings.HasPrefix(cleaned, "/api/portal/tasks/") || cleaned != trimmed {
		return "", false
	}
	return cleaned, true
}

func validateVideoResultURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if trimmed == "" || err != nil || parsed.User != nil || parsed.Hostname() == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", false
	}
	return trimmed, true
}

func extractErrorCodeAndMessage(rawErr any, fallbackCode, fallbackMsg string) (string, string) {
	code, msg := strings.TrimSpace(fallbackCode), strings.TrimSpace(fallbackMsg)
	switch v := rawErr.(type) {
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			msg = trimmed
		}
	case map[string]any:
		if c, ok := v["code"].(string); ok && strings.TrimSpace(c) != "" {
			code = strings.TrimSpace(c)
		}
		if m, ok := v["message"].(string); ok && strings.TrimSpace(m) != "" {
			msg = strings.TrimSpace(m)
		} else if e, ok := v["error"].(string); ok && strings.TrimSpace(e) != "" {
			msg = strings.TrimSpace(e)
		}
	}
	return code, msg
}

func looksLikeBillingOrBalanceLeak(text string) bool {
	lower := strings.ToLower(text)
	for _, token := range []string{
		"balance", "credit", "credits", "points", "insufficient_balance",
		"insufficient balance", "insufficient_funds", "insufficient funds",
		"payment_required", "wallet", "top up", "top-up", "余额", "点数", "充值", "欠费",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func SanitizeUpstreamError(raw string, statusCode int) string {
	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "upstream authentication failed"
	case http.StatusPaymentRequired:
		return "upstream provider temporarily unavailable"
	case http.StatusRequestEntityTooLarge:
		return "request payload or media exceeds provider limit"
	}
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		if statusCode >= http.StatusInternalServerError {
			return "upstream video service temporarily unavailable"
		}
		return "upstream video request failed"
	}
	if looksLikeBillingOrBalanceLeak(cleaned) {
		return "upstream provider temporarily unavailable"
	}
	cleaned = common.MaskSensitiveInfo(cleaned)
	words := strings.Fields(cleaned)
	for i, w := range words {
		if strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") {
			words[i] = relaycommon.SanitizeURLForLog(w)
		}
	}
	cleaned = strings.Join(words, " ")
	if len(cleaned) > 512 {
		return cleaned[:512] + "..."
	}
	return cleaned
}

func SanitizeJobResponse(publicTaskID string, respBody []byte) []byte {
	var job JobResponse
	if err := common.Unmarshal(respBody, &job); err != nil {
		b, _ := common.Marshal(SanitizedTaskData{ID: publicTaskID, Status: "submitted"})
		return b
	}
	sanitized := SanitizedTaskData{ID: publicTaskID, Status: normalizeStatusLabel(job.Status)}
	if sanitized.ID == "" {
		sanitized.ID = job.ID
	}
	if job.Progress != nil {
		sanitized.Progress = clampProgress(*job.Progress, false)
	}
	if len(job.Tasks) == 1 {
		item := job.Tasks[0]
		sanitized.Status = normalizeStatusLabel(item.Status)
		terminal := sanitized.Status == "succeeded" || sanitized.Status == "failed"
		if item.Progress != nil {
			sanitized.Progress = clampProgress(*item.Progress, terminal)
		} else if terminal {
			sanitized.Progress = 100
		}
		if validURL, ok := validateVideoResultURL(item.VideoURL); ok {
			sanitized.VideoURL = validURL
		} else if dlPath, ok := ValidateRelativeDownloadPath(item.DownloadURL); ok {
			sanitized.DownloadPath = dlPath
		}
		sanitized.ExpiresAt = strings.TrimSpace(item.ExpiresAt)
		if sanitized.Status == "succeeded" {
			if item.InputSeconds != nil && *item.InputSeconds >= 0 && *item.InputSeconds <= relaycommon.MaxTaskDurationSeconds {
				sanitized.InputVideoDuration = item.InputSeconds
			}
			if job.DynamicRange == "sdr" || job.DynamicRange == "hdr" {
				sanitized.DynamicRange = job.DynamicRange
			}
			if job.OutputFormat == "mov" {
				sanitized.OutputFormat = "mov"
			}
			if job.FPS > 0 && job.FPS <= 240 {
				sanitized.FPS = job.FPS
			}
			if wan3common.ValidOutputRatio(job.Ratio) {
				sanitized.Ratio = job.Ratio
			}
			frame := strings.TrimSpace(item.LastFrameURL)
			if strings.HasPrefix(frame, "https://") && ValidatePublicMediaURL(frame) == nil {
				sanitized.LastFrameURL = frame
			}
			if item.Seconds > 0 && item.Seconds <= relaycommon.MaxTaskDurationSeconds {
				sanitized.OutputVideoDuration = item.Seconds
			}
			sanitized.Resolution, _ = billing_setting.NormalizeVideoResolution(job.Resolution)
		}
		if strings.EqualFold(item.Status, "canceled") || strings.EqualFold(item.Status, "cancelled") {
			sanitized.ErrorCode, sanitized.Error = "task_canceled", "task canceled"
		} else if sanitized.Status == "failed" {
			code, msg := extractErrorCodeAndMessage(item.Error, item.ErrorCode, item.Message)
			if code != "" && !looksLikeBillingOrBalanceLeak(code) {
				sanitized.ErrorCode = code
			}
			if msg != "" {
				sanitized.Error = SanitizeUpstreamError(msg, 0)
			}
		}
	} else if sanitized.Status == "" {
		sanitized.Status = "queued"
	}
	b, _ := common.Marshal(sanitized)
	return b
}

func clampProgress(p int, terminal bool) int {
	if terminal {
		return 100
	}
	if p < 0 {
		return 0
	}
	if p >= 100 {
		return 99
	}
	return p
}

func normalizeStatusLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued", "pending":
		return "queued"
	case "submitted":
		return "submitted"
	case "running", "processing", "in_progress":
		return "running"
	case "succeeded", "completed":
		return "succeeded"
	case "failed", "canceled", "cancelled":
		return "failed"
	default:
		return ""
	}
}
