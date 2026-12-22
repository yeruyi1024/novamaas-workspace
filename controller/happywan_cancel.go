package controller

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/relay/channel/task/bgwhcm"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

var happyWanCancels singleflight.Group

// CancelHappyWanTask accepts the public ID returned by any HappyWan submission
// format. Like a realtime fetch, it leaves terminal writes and refunds to polling.
func CancelHappyWanTask(c *gin.Context) {
	task, exists, err := model.GetByTaskId(c.GetInt("id"), c.Param("task_id"))
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if !exists || !nativeTaskAllowed(c, task) || !task.IsHappyWanVideo() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	ch, err := model.CacheGetChannel(task.ChannelId)
	if err != nil || ch == nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if (ch.Type != constant.ChannelTypeAli && ch.Type != constant.ChannelTypeBGWHCM) ||
		(task.Platform != constant.TaskPlatformDashScope && string(task.Platform) != strconv.Itoa(ch.Type)) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	result, _, _ := happyWanCancels.Do(strconv.FormatInt(task.ID, 10), func() (any, error) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		return cancelHappyWan(ctx, task, ch), nil
	})
	status := result.(int)
	if status == http.StatusOK {
		c.JSON(status, gin.H{"request_id": c.GetString(common.RequestIdKey)})
		return
	}
	if status == http.StatusBadRequest {
		c.Set("dashscope_error", map[string]string{
			"code": "UnsupportedOperation", "message": "Only pending tasks can be canceled.",
		})
	}
	c.AbortWithStatus(status)
}

func cancelHappyWan(ctx context.Context, task *model.Task, ch *model.Channel) int {
	switch task.Status {
	case model.TaskStatusFailure:
		if gjson.GetBytes(task.Data, "output.task_status").String() == "CANCELED" ||
			gjson.GetBytes(task.Data, "error_code").String() == "task_canceled" {
			return http.StatusOK
		}
		return http.StatusBadRequest
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued:
	default:
		return http.StatusBadRequest
	}

	base := strings.TrimRight(ch.GetBaseURL(), "/")
	if base == "" {
		base = constant.ChannelBaseURLs[ch.Type]
	}
	key, proxy := task.PrivateData.Key, ch.GetSetting().Proxy
	id, tagged := strings.CutPrefix(task.PrivateData.UpstreamTaskID, model.BGWHCMDashScopePrefix)
	if key == "" || !ali.ValidTaskID(id) {
		return http.StatusServiceUnavailable
	}
	// BGWHCM also supports being configured as a DashScope-compatible Ali channel.
	u, err := url.Parse(base)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	portal := ch.Type == constant.ChannelTypeBGWHCM || strings.EqualFold(u.Hostname(), "www.bgwhcm.com") || strings.EqualFold(u.Hostname(), "bgwhcm.com")
	legacy := ch.Type == constant.ChannelTypeBGWHCM && task.Platform != constant.TaskPlatformDashScope && !tagged
	if legacy && (task.Status != model.TaskStatusQueued || id != task.TaskID) {
		// Legacy portal submissions use a client job ID, including for in-flight intents.
		return http.StatusBadRequest
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	// Never follow a redirect for a state-changing provider operation.
	httpClient := *client
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	path := constant.DashScopeTasksPath + id + "/cancel"
	jobID := id
	if portal {
		if !legacy {
			var status int
			jobID, status = bgwhcm.PendingJobID(ctx, &httpClient, base, key, id)
			if status == http.StatusNotFound {
				// A completed or previously canceled job is absent from the active list.
				return checkHappyWanState(base, key, id, proxy, http.StatusBadGateway)
			}
			if status != http.StatusOK {
				return status
			}
		}
		path = "/api/portal/jobs/" + jobID + "/cancel"
	} else if status := checkHappyWanState(base, key, id, proxy, 0); status != 0 {
		return status
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, nil)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return http.StatusBadGateway
	}
	defer resp.Body.Close()
	if !legacy {
		ali.InvalidateDashScopeTask(base, key, id, proxy)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return http.StatusTooManyRequests
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return http.StatusBadGateway
	}
	if resp.StatusCode == http.StatusConflict || gjson.GetBytes(body, "code").String() == "UnsupportedOperation" {
		return http.StatusBadRequest
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return http.StatusBadGateway
	}
	if portal && resp.StatusCode == http.StatusNoContent {
		return http.StatusOK
	}
	reply := gjson.ParseBytes(body)
	if !gjson.ValidBytes(body) || !reply.IsObject() || reply.Get("error").Exists() || reply.Get("code").String() != "" {
		return http.StatusBadGateway
	}
	if portal {
		if returned := reply.Get("job.id").String(); returned != "" && returned != jobID {
			return http.StatusBadGateway
		}
		// BGWHCM returns HTTP 200 even if no task could be canceled.
		switch reply.Get("canceled").Raw {
		case "1":
			return http.StatusOK
		case "0":
			if strings.EqualFold(reply.Get("job.status").String(), "canceled") {
				return http.StatusOK
			}
			return http.StatusBadRequest
		}
	} else if reply.Get("request_id").String() != "" {
		return http.StatusOK
	}
	return http.StatusBadGateway
}

// A zero result allows a pending DashScope task to proceed to cancellation.
func checkHappyWanState(base, key, id, proxy string, pendingResult int) int {
	resp, err := ali.FetchDashScopeTask(base, key, id, proxy, true)
	if err == ali.ErrQueryBusy {
		return http.StatusTooManyRequests
	}
	if err != nil {
		return http.StatusBadGateway
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return http.StatusTooManyRequests
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		return http.StatusBadGateway
	}
	switch gjson.GetBytes(body, "output.task_status").String() {
	case "CANCELED":
		return http.StatusOK
	case "PENDING":
		return pendingResult
	default:
		return http.StatusBadRequest
	}
}
