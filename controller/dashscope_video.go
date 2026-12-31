package controller

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

// Only the poller persists a terminal state and handles settlement/refund.
// Reads share the upstream status cache and serve completed jobs locally.
func DashScopeTaskFetch(c *gin.Context) {
	id := c.Param("task_id")
	task, exists, err := model.GetByTaskId(c.GetInt("id"), id)
	if err != nil {
		c.AbortWithStatus(500)
		return
	}
	if !exists || task.Platform != constant.TaskPlatformDashScope || !nativeTaskAllowed(c, task) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	raw := task.Data
	if !task.IsDashScopeDraft() && task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure {
		ch, err := model.CacheGetChannel(task.ChannelId)
		if err != nil || ch == nil || !constant.DashScopeChannelMatchesPath(ch.Type, constant.DashScopeVideoPath) {
			c.AbortWithStatus(503)
			return
		}
		base := ch.GetBaseURL()
		if base == "" {
			base = constant.ChannelBaseURLs[ch.Type]
		}
		a := ali.NativeAdaptor{}
		resp, err := a.FetchTask(base, task.PrivateData.Key, map[string]any{"task_id": task.GetUpstreamTaskID(), "realtime": true}, ch.GetSetting().Proxy)
		// If the shared query budget is exhausted, keep the last persisted
		// PENDING/RUNNING snapshot. Only the worker settles the task.
		if err != ali.ErrQueryBusy {
			if err != nil {
				c.AbortWithStatus(http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				if resp.StatusCode == http.StatusTooManyRequests {
					c.AbortWithStatus(429)
				} else {
					c.AbortWithStatus(502)
				}
				return
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				c.AbortWithStatus(http.StatusBadGateway)
				return
			}
			raw = a.SanitizeTaskData(id, body)
		}
	}
	var data map[string]any
	if common.Unmarshal(raw, &data) != nil || data == nil {
		c.AbortWithStatus(502)
		return
	}
	output, ok := data["output"].(map[string]any)
	if !ok {
		c.AbortWithStatus(502)
		return
	}
	output["task_id"] = id
	if task.PrivateData.Draft != nil {
		output["id"] = id
	}
	if task.Status == model.TaskStatusFailure && output["task_status"] != "CANCELED" && output["task_status"] != "FAILED" {
		output["task_status"] = "FAILED"
		output["code"] = "TaskFailed"
		output["message"] = "Video generation failed or timed out."
		delete(data, "usage")
	}
	data["request_id"] = c.GetString(common.RequestIdKey)
	if task.IsHappyWanVideo() {
		name := nativeTaskModel(task)
		if _, base, _, ok := billing_setting.InferResolutionFromModelName(name); ok {
			name = base
		}
		data["model"] = name
	}
	c.JSON(http.StatusOK, data)
}
