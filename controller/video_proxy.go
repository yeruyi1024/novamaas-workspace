package controller

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/runtimewatch"
	taskbgwhcm "github.com/QuantumNous/new-api/relay/channel/task/bgwhcm"
	channelsettings "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
)

const videoContentProxyTimeout = 600 * time.Second

type videoContentInfoResponse struct {
	DeliveryMode channelsettings.VideoContentDeliveryMode `json:"delivery_mode"`
	URL          string                                   `json:"url,omitempty"`
}

// videoProxyError returns a standardized OpenAI-style error response.
func videoProxyError(c *gin.Context, status int, errType, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
		},
	})
}

func getAuthorizedVideoTask(c *gin.Context) (*model.Task, *model.Channel, bool) {
	taskID := c.Param("task_id")
	if taskID == "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return nil, nil, false
	}

	userID := c.GetInt("id")
	var task *model.Task
	var exists bool
	var err error
	if c.GetInt("role") >= common.RoleAdminUser {
		task, exists, err = model.GetByTaskIdForAdmin(taskID)
	} else {
		task, exists, err = model.GetByTaskId(userID, taskID)
	}
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to query task %s: %s", taskID, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return nil, nil, false
	}
	if !exists || task == nil {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return nil, nil, false
	}

	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Task is not completed yet, current status: %s", task.Status))
		return nil, nil, false
	}

	channel, err := model.CacheGetChannel(task.ChannelId)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to get channel for task %s: %s", taskID, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to retrieve channel information")
		return nil, nil, false
	}
	return task, channel, true
}

func validateVideoContentURL(videoURL, proxy string) error {
	if proxy == "" {
		return service.ValidateSSRFProtectedFetchURL(videoURL)
	}
	fetchSetting := system_setting.GetFetchSetting()
	return common.ValidateURLWithFetchSetting(videoURL, fetchSetting.EnableSSRFProtection, fetchSetting.AllowPrivateIp, fetchSetting.DomainFilterMode, fetchSetting.IpFilterMode, fetchSetting.DomainList, fetchSetting.IpList, fetchSetting.AllowedPorts, fetchSetting.ApplyIPFilterForDomain)
}

func shouldRedirectVideoContent(task *model.Task, channel *model.Channel, videoURL string) bool {
	if task == nil || channel == nil || channel.GetOtherSettings().VideoContentDeliveryMode == channelsettings.VideoContentDeliveryModeProxy {
		return false
	}
	switch channel.Type {
	case constant.ChannelTypeGemini, constant.ChannelTypeVertexAi, constant.ChannelTypeOpenAI, constant.ChannelTypeSora:
		return false
	}
	videoURL = strings.TrimSpace(videoURL)
	if videoURL == "" || strings.HasPrefix(videoURL, "data:") || isTaskProxyContentURL(videoURL, task.TaskID) {
		return false
	}
	parsed, err := url.Parse(videoURL)
	if err != nil || parsed.User != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

// GetVideoContentInfo lets authenticated browser clients distinguish a direct
// redirect from a same-origin proxy before starting the download. Browsers can
// then navigate to the redirect URL without applying fetch/XHR CORS checks.
func GetVideoContentInfo(c *gin.Context) {
	task, channel, ok := getAuthorizedVideoTask(c)
	if !ok {
		return
	}
	if channel.Type == constant.ChannelTypeBGWHCM && isBGWHCMTaskExpired(task) {
		videoProxyError(c, http.StatusGone, "invalid_request_error", "Video content has expired")
		return
	}

	response := videoContentInfoResponse{DeliveryMode: channelsettings.VideoContentDeliveryModeProxy}
	videoURL := strings.TrimSpace(task.GetResultURL())
	if channel.Type == constant.ChannelTypeBGWHCM {
		videoURL = strings.TrimSpace(task.PrivateData.ResultURL)
	}
	if c.GetBool("agent_media_read") || !shouldRedirectVideoContent(task, channel, videoURL) {
		common.ApiSuccess(c, response)
		return
	}

	if err := validateVideoContentURL(videoURL, channel.GetSetting().Proxy); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Video URL blocked for task %s: %v", task.TaskID, err))
		videoProxyError(c, http.StatusForbidden, "server_error", fmt.Sprintf("request blocked: %v", err))
		return
	}

	response.DeliveryMode = channelsettings.VideoContentDeliveryModeRedirect
	response.URL = videoURL
	c.Header("Cache-Control", "private, no-store")
	common.ApiSuccess(c, response)
}

func VideoProxy(c *gin.Context) {
	if runtimewatch.Enabled() {
		c.Request = c.Request.WithContext(runtimewatch.WithCategory(c.Request.Context(), "video"))
	}
	taskID := c.Param("task_id")
	task, channel, ok := getAuthorizedVideoTask(c)
	if !ok {
		return
	}
	isBGWHCM := channel.Type == constant.ChannelTypeBGWHCM
	if isBGWHCM && isBGWHCMTaskExpired(task) {
		videoProxyError(c, http.StatusGone, "invalid_request_error", "Video content has expired")
		return
	}
	baseURL := channel.GetBaseURL()
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}

	var videoURL string
	proxy := channel.GetSetting().Proxy
	client := service.GetSSRFProtectedHTTPClient()
	if proxy != "" {
		// 渠道代理路径的连接由代理侧建立，无法做拨号时逐 IP 校验，
		// 因此后面对 videoURL 保留请求前的一次性 SSRF 校验。
		proxyClient, err := service.GetHttpClientWithProxy(proxy)
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to create proxy client for task %s: %s", taskID, err.Error()))
			videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to create proxy client")
			return
		}
		client = proxyClient
	}
	// The content endpoint owns its 600-second deadline. A shorter global
	// RELAY_TIMEOUT must not silently retain the old 60-second behavior here.
	videoClient := *client
	videoClient.Timeout = 0
	client = &videoClient

	ctx, cancel := context.WithTimeout(c.Request.Context(), videoContentProxyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "", nil)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to create request: %s", err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to create proxy request")
		return
	}

	agentRead := c.GetBool("agent_media_read")
	forceServerProxy := agentRead
	switch channel.Type {
	case constant.ChannelTypeGemini:
		apiKey := task.PrivateData.Key
		if apiKey == "" {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Missing stored API key for Gemini task %s", taskID))
			videoProxyError(c, http.StatusInternalServerError, "server_error", "API key not stored for task")
			return
		}
		videoURL, err = getGeminiVideoURL(channel, task, apiKey)
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to resolve Gemini video URL for task %s: %s", taskID, err.Error()))
			videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to resolve Gemini video URL")
			return
		}
		req.Header.Set("x-goog-api-key", apiKey)
	case constant.ChannelTypeVertexAi:
		videoURL, err = getVertexVideoURL(channel, task)
		if err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to resolve Vertex video URL for task %s: %s", taskID, err.Error()))
			videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to resolve Vertex video URL")
			return
		}
	case constant.ChannelTypeOpenAI, constant.ChannelTypeSora:
		videoURL = fmt.Sprintf("%s/v1/videos/%s/content", baseURL, task.GetUpstreamTaskID())
		req.Header.Set("Authorization", "Bearer "+channel.Key)
	case constant.ChannelTypeBGWHCM:
		videoURL = strings.TrimSpace(task.PrivateData.ResultURL)
		if videoURL == "" || isTaskProxyContentURL(videoURL, task.TaskID) {
			resolvedURL, authKey, resolveErr := resolveBGWHCMDownloadURL(channel, task)
			if resolveErr != nil {
				logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to resolve BGWHCM download URL for task %s: %s", taskID, resolveErr.Error()))
				videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
				return
			}
			videoURL = resolvedURL
			forceServerProxy = true
			req.Header.Set("Authorization", "Bearer "+authKey)
			videoClient.CheckRedirect = bgwhcmSafeRedirectCheck(proxy)
		}
	default:
		// Video URL is stored in PrivateData.ResultURL (fallback to FailReason for old data)
		videoURL = task.GetResultURL()
	}

	videoURL = strings.TrimSpace(videoURL)
	if videoURL == "" {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Video URL is empty for task %s", taskID))
		videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		return
	}

	if strings.HasPrefix(videoURL, "data:") {
		if err := writeVideoDataURL(c, videoURL); err != nil {
			logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to decode video data URL for task %s: %s", taskID, err.Error()))
			videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		}
		return
	}

	if err := validateVideoContentURL(videoURL, proxy); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Video URL blocked for task %s: %v", taskID, err))
		videoProxyError(c, http.StatusForbidden, "server_error", fmt.Sprintf("request blocked: %v", err))
		return
	}

	if !forceServerProxy && shouldRedirectVideoContent(task, channel, videoURL) {
		c.Header("Cache-Control", "private, no-store")
		c.Redirect(http.StatusFound, videoURL)
		return
	}

	if isBGWHCM && isTaskProxyContentURL(videoURL, task.TaskID) {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Blocked self-referential video proxy URL for task %s", taskID))
		videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		return
	}

	req.URL, err = url.Parse(videoURL)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to parse URL %s: %s", videoURL, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to create proxy request")
		return
	}
	if isBGWHCM || agentRead {
		if rangeHeader := strings.TrimSpace(c.GetHeader("Range")); rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to fetch video from %s: %s", videoURL, err.Error()))
		videoProxyError(c, http.StatusBadGateway, "server_error", "Failed to fetch video content")
		return
	}
	defer resp.Body.Close()

	if (isBGWHCM || agentRead) && (resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusNotFound) {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Video content expired or unavailable (%d) for task %s", resp.StatusCode, taskID))
		videoProxyError(c, http.StatusGone, "invalid_request_error", "Video content has expired or is no longer available")
		return
	}
	if resp.StatusCode != http.StatusOK && !((isBGWHCM || agentRead) && resp.StatusCode == http.StatusPartialContent) {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Upstream returned status %d for %s", resp.StatusCode, videoURL))
		videoProxyError(c, http.StatusBadGateway, "server_error",
			fmt.Sprintf("Upstream service returned status %d", resp.StatusCode))
		return
	}

	for key, values := range resp.Header {
		if agentRead {
			switch http.CanonicalHeaderKey(key) {
			case "Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "Etag":
			default:
				continue
			}
		}
		for _, value := range values {
			c.Writer.Header().Add(key, value)
		}
	}

	if isBGWHCM || agentRead {
		c.Writer.Header().Set("Cache-Control", "private, no-store")
	} else {
		c.Writer.Header().Set("Cache-Control", "public, max-age=86400")
	}
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err = io.Copy(c.Writer, resp.Body); err != nil {
		logger.LogError(c.Request.Context(), fmt.Sprintf("Failed to stream video content: %s", err.Error()))
	}
}

func writeVideoDataURL(c *gin.Context, dataURL string) error {
	parts := strings.SplitN(dataURL, ",", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid data url")
	}

	header := parts[0]
	payload := parts[1]
	if !strings.HasPrefix(header, "data:") || !strings.Contains(header, ";base64") {
		return fmt.Errorf("unsupported data url")
	}

	mimeType := strings.TrimPrefix(header, "data:")
	mimeType = strings.TrimSuffix(mimeType, ";base64")
	if mimeType == "" {
		mimeType = "video/mp4"
	}

	videoBytes, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		videoBytes, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return err
		}
	}

	c.Writer.Header().Set("Content-Type", mimeType)
	c.Writer.Header().Set("Cache-Control", "public, max-age=86400")
	c.Writer.WriteHeader(http.StatusOK)
	_, err = c.Writer.Write(videoBytes)
	return err
}

func isBGWHCMTaskExpired(task *model.Task) bool {
	if task == nil || len(task.Data) == 0 {
		return false
	}
	var sanitized taskbgwhcm.SanitizedTaskData
	if err := common.Unmarshal(task.Data, &sanitized); err != nil {
		return false
	}
	expiresAt := strings.TrimSpace(sanitized.ExpiresAt)
	if expiresAt == "" {
		return false
	}
	parsed, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339Nano, expiresAt)
		if err != nil {
			return false
		}
	}
	return time.Now().After(parsed)
}

func resolveBGWHCMDownloadURL(channel *model.Channel, task *model.Task) (string, string, error) {
	if channel == nil || task == nil {
		return "", "", fmt.Errorf("missing channel or task")
	}
	var sanitized taskbgwhcm.SanitizedTaskData
	if len(task.Data) > 0 {
		_ = common.Unmarshal(task.Data, &sanitized)
	}
	dlPath, ok := taskbgwhcm.ValidateRelativeDownloadPath(sanitized.DownloadPath)
	if !ok {
		return "", "", fmt.Errorf("missing valid BGWHCM download_path")
	}
	origin := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	if origin == "" {
		origin = strings.TrimRight(constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM], "/")
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil || (parsedOrigin.Scheme != "http" && parsedOrigin.Scheme != "https") || parsedOrigin.Hostname() == "" || parsedOrigin.User != nil {
		return "", "", fmt.Errorf("invalid BGWHCM channel base URL")
	}
	authKey := strings.TrimSpace(task.PrivateData.Key)
	if authKey == "" {
		nextKey, _, keyErr := channel.GetNextEnabledKey()
		if keyErr == nil {
			authKey = strings.TrimSpace(nextKey)
		}
	}
	if authKey == "" {
		return "", "", fmt.Errorf("missing BGWHCM channel key")
	}
	return origin + dlPath, authKey, nil
}

func bgwhcmSafeRedirectCheck(proxy string) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("stopped after 5 redirects")
		}
		// Never forward BGWHCM Authorization credentials to a redirected target.
		req.Header.Del("Authorization")
		if err := validateVideoContentURL(req.URL.String(), proxy); err != nil {
			return fmt.Errorf("redirect target blocked: %w", err)
		}
		return nil
	}
}
