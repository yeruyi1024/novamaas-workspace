package tencent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	_ "golang.org/x/image/webp"
)

type imageAdaptor struct{ openai.Adaptor }

func ValidateImageChannel(info *relaycommon.RelayInfo) error {
	if info.RelayMode != relayconstant.RelayModeImagesGenerations || info.OriginModelName != common.HyImageModel || info.UpstreamModelName != common.HyImageModel || info.ChannelType != constant.ChannelTypeTencent || strings.TrimSpace(info.ApiKey) == "" || strings.ContainsAny(info.ApiKey, "|\r\n") {
		return errors.New("hy-image-v3.5 requires a Tencent TokenHub image channel and /v1/images/generations")
	}
	base := strings.TrimRight(info.ChannelBaseUrl, "/")
	if base != "" && base != constant.ChannelBaseURLs[constant.ChannelTypeTencent] && base != tokenHubBaseURL {
		return errors.New("invalid Tencent TokenHub base URL")
	}
	if len(info.ParamOverride) > 0 || len(info.HeadersOverride) > 0 {
		return errors.New("hy-image-v3.5 does not allow request overrides")
	}
	return nil
}

func (*imageAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return tokenHubBaseURL + "/v1/wand/hunyuan-image/generation", nil
}
func (*imageAdaptor) SetupRequestHeader(_ *gin.Context, h *http.Header, info *relaycommon.RelayInfo) error {
	h.Set("Authorization", "Bearer "+info.ApiKey)
	h.Set("Content-Type", "application/json")
	return nil
}
func (a *imageAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (any, error) {
	return channel.DoAPIRequestWithContext(c.Request.Context(), a, c, info, body)
}

type imageRequest struct {
	Model          string              `json:"model"`
	TaskType       string              `json:"task_type"`
	Messages       []map[string]string `json:"messages"`
	Size           *string             `json:"size,omitempty"`
	AllowAutoMulti bool                `json:"allow_auto_multi"`
}

func (*imageAdaptor) ConvertImageRequest(_ *gin.Context, info *relaycommon.RelayInfo, req dto.ImageRequest) (any, error) {
	if err := ValidateImageChannel(info); err != nil {
		return nil, err
	}
	body := imageRequest{Model: common.HyImageModel, TaskType: "text2image", Messages: []map[string]string{{"role": "user", "content": req.Prompt}}}
	if req.Size != "" && req.Size != "auto" {
		body.Size = &req.Size
	}
	return body, nil
}

type ImageResult struct {
	Image   []byte
	Usage   dto.Usage
	Failure string
}
type imageResponse struct {
	Status        string          `json:"status"`
	RequestID     string          `json:"request_id"`
	Error         json.RawMessage `json:"error"`
	TokenHubUsage struct {
		Total json.RawMessage `json:"total_tokens"`
	} `json:"tokenhub_usage"`
	Usage struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
		Total      int `json:"total_tokens"`
	} `json:"usage"`
	Choices []struct {
		Delta struct {
			Type  string `json:"type"`
			Image struct {
				URL string `json:"url"`
			} `json:"image"`
		} `json:"delta"`
	} `json:"choices"`
}

var requestIDPattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var deliveryHost = regexp.MustCompile(`^aigc-output-image-file-[0-9]+\.cos\.ap-guangzhou\.myqcloud\.com$`)

func (*imageAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	defer resp.Body.Close()
	info.HyImageTokens = 0
	result := &ImageResult{}
	fail := func(stage string) (any, *types.NewAPIError) {
		result.Failure = stage
		return result, types.NewErrorWithStatusCode(errors.New("Tencent image generation could not be verified"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	c.Set(common.UpstreamRequestIdKey, "")
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var r imageResponse
	if err != nil || len(data) > limit || common.Unmarshal(data, &r) != nil {
		return fail("invalid_response")
	}
	if requestIDPattern.MatchString(r.RequestID) {
		c.Set(common.UpstreamRequestIdKey, r.RequestID)
	}
	var tokens int
	usageErr := common.Unmarshal(r.TokenHubUsage.Total, &tokens)
	if usageErr == nil && tokens > 0 && tokens <= common.HyImageMaxTokens {
		info.HyImageTokens = tokens
	}
	hasError := len(r.Error) > 0 && string(r.Error) != "null"
	// Only an explicit rejection without any evidence of execution is refundable.
	denied := resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 400 && r.Status == "failed"
	noUsage := r.Usage.Total == 0 && r.Usage.Prompt == 0 && r.Usage.Completion == 0 && (len(r.TokenHubUsage.Total) == 0 || string(r.TokenHubUsage.Total) == "0")
	if denied && hasError && noUsage && len(r.Choices) == 0 && (r.Status == "" || r.Status == "failed") {
		return fail("rejected")
	}
	if resp.StatusCode != http.StatusOK || hasError || r.Status != "succeeded" {
		if r.Status == "partial" {
			return fail("partial")
		}
		return fail("upstream_unknown")
	}
	if info.HyImageTokens == 0 {
		return fail("invalid_usage")
	}
	if len(r.Choices) != 1 || r.Choices[0].Delta.Image.URL == "" || (r.Choices[0].Delta.Type != "" && r.Choices[0].Delta.Type != "image") {
		return fail("invalid_output")
	}
	if c.GetString(common.UpstreamRequestIdKey) == "" {
		return fail("invalid_request_id")
	}
	result.Image, err = downloadImage(c.Request.Context(), r.Choices[0].Delta.Image.URL)
	if err != nil {
		return fail("download_failed")
	}
	result.Usage = dto.Usage{
		PromptTokens:     min(common.MaxQuota, max(0, r.Usage.Prompt)),
		CompletionTokens: min(common.MaxQuota, max(0, r.Usage.Completion)),
		TotalTokens:      min(common.MaxQuota, max(0, r.Usage.Total)),
	}
	info.SetFirstResponseTime()
	return result, nil
}

func downloadImage(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || !deliveryHost.MatchString(u.Host) || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("invalid delivery host")
	}
	u.Scheme = "https"
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	client := *service.PublicImageClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const maxBytes = 20 << 20
	for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			break
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
			resp.Body.Close()
			if resp.StatusCode >= 500 {
				continue
			}
			break
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		if err != nil {
			continue
		}
		if len(data) > maxBytes {
			break
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (format != "jpeg" && format != "png" && format != "webp") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 4194304 {
			break
		}
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			break
		}
		return data, nil
	}
	return nil, errors.New("image delivery failed")
}
