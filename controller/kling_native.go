package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	taskkling "github.com/QuantumNous/new-api/relay/channel/task/kling"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const maxKlingNativeQueryTaskIDs = 50

var klingTaskPlatform = constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKling))

// RelayKlingTaskFetch serves Kling 4.0's native GET /tasks?task_ids=... and
// GET /kling/tasks?task_ids=... endpoints from locally owned tasks, hiding
// private upstream task IDs and respecting owner/token access boundaries.
func RelayKlingTaskFetch(c *gin.Context) {
	requestID := c.GetString(common.RequestIdKey)
	rawTaskIDs := strings.TrimSpace(c.Query("task_ids"))
	if rawTaskIDs == "" {
		respondKlingNativeError(c, http.StatusBadRequest, "task_ids is required", requestID)
		return
	}

	parts := strings.Split(rawTaskIDs, ",")
	seen := make(map[string]struct{}, len(parts))
	taskIDs := make([]string, 0, len(parts))
	for _, raw := range parts {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if strings.Contains(id, "/") || strings.Contains(id, "..") {
			respondKlingNativeError(c, http.StatusBadRequest, "invalid task_ids", requestID)
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		taskIDs = append(taskIDs, id)
	}
	if len(taskIDs) == 0 || len(taskIDs) > maxKlingNativeQueryTaskIDs {
		respondKlingNativeError(c, http.StatusBadRequest, "invalid task_ids", requestID)
		return
	}

	isAdmin := c.GetInt("role") >= common.RoleAdminUser
	userID := c.GetInt("id")
	tasks := make([]*model.Task, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		var (
			task   *model.Task
			exists bool
			err    error
		)
		if isAdmin {
			task, exists, err = model.GetByTaskIdForAdmin(taskID)
		} else {
			task, exists, err = model.GetByTaskId(userID, taskID)
		}
		if err != nil {
			respondKlingNativeError(c, http.StatusInternalServerError, "failed to read task", requestID)
			return
		}
		if !exists || task == nil || !isKlingTaskPlatform(task.Platform) {
			if len(taskIDs) == 1 {
				respondKlingNativeError(c, http.StatusNotFound, "task not found", requestID)
				return
			}
			continue
		}
		if !klingNativeTaskAllowed(c, task) {
			if len(taskIDs) == 1 {
				respondKlingNativeError(c, http.StatusForbidden, "the token cannot access this task", requestID)
				return
			}
			continue
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		respondKlingNativeError(c, http.StatusNotFound, "task not found", requestID)
		return
	}

	body, err := taskkling.BuildKling4NativeTaskResponse(tasks, requestID)
	if err != nil {
		respondKlingNativeError(c, http.StatusInternalServerError, "failed to encode task response", requestID)
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}

func isKlingTaskPlatform(platform constant.TaskPlatform) bool {
	return platform == klingTaskPlatform || platform == constant.TaskPlatform(taskkling.ChannelName)
}

func klingNativeTaskAllowed(c *gin.Context, task *model.Task) bool {
	if value := common.GetContextKeyString(c, constant.ContextKeyTokenSpecificChannelId); value != "" && value != strconv.Itoa(task.ChannelId) {
		return false
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	value, exists := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !exists {
		return false
	}
	allowed, ok := value.(map[string]bool)
	if !ok {
		return false
	}
	modelName := task.Properties.OriginModelName
	if modelName == "" {
		modelName = task.Properties.UpstreamModelName
	}
	_, exists = allowed[ratio_setting.FormatMatchingModelName(modelName)]
	return exists
}

func respondKlingNativeError(c *gin.Context, statusCode int, message, requestID string) {
	code := 1200
	switch statusCode {
	case http.StatusBadRequest:
		code = 1201
	case http.StatusUnauthorized:
		code = 1000
	case http.StatusForbidden:
		code = 1103
	case http.StatusNotFound:
		code = 1203
	case http.StatusTooManyRequests:
		code = 1302
	case http.StatusInternalServerError:
		code = 5000
	case http.StatusServiceUnavailable:
		code = 5001
	case http.StatusGatewayTimeout:
		code = 5002
	default:
		if statusCode >= http.StatusInternalServerError {
			code = 5000
		}
	}
	c.JSON(statusCode, gin.H{
		"code":       code,
		"message":    message,
		"request_id": requestID,
	})
}
