package controller

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const agentImageBillingTask = "agent_image_billing_task"

var imageWake = make(chan struct{}, 1)

// The database queue survives server restarts. Never replay an already
// dispatched generation just because a worker lost its connection.
func RunAgentImageQueue() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	slots := make(chan struct{}, 4)
	for {
		select {
		case <-ticker.C:
		case <-imageWake:
		}
		// Requests with no acknowledgement are never safe to submit again.
		cutoff := common.GetTimestamp() - int64((20 * time.Minute).Seconds())
		var stale []model.Task
		if err := model.DB.Where("platform = ? AND status = ? AND start_time > 0 AND start_time < ?", model.AgentImagePlatform, model.TaskStatusInProgress, cutoff).Limit(4).Find(&stale).Error; err == nil {
			for i := range stale {
				t := &stale[i]
				t.Status = model.TaskStatusFailure
				t.FailReason = "Worker interrupted. Billing requires reconciliation."
				if err := model.FinishAgentImage(t); err != nil {
					common.SysError(err.Error())
				}
			}
		}
		var ids []string
		if err := model.DB.Model(&model.Task{}).Where("platform = ? AND status = ?", model.AgentImagePlatform, model.TaskStatusQueued).Order("id").Limit(cap(slots)).Pluck("task_id", &ids).Error; err != nil {
			common.SysError(err.Error())
			continue
		}
		for _, id := range ids {
			slots <- struct{}{}
			go func() {
				defer func() {
					<-slots
					if recover() != nil {
						common.SysError("agent image requires reconciliation: " + id)
					}
				}()
				RunAgentImage(id)
			}()
		}
	}
}

type imageWriter struct {
	bytes.Buffer
	header http.Header
	code   int
}

// Gin flushes even non-streaming upstream bodies at the end of a relay.
func (w *imageWriter) Flush()               {}
func (w *imageWriter) Header() http.Header  { return w.header }
func (w *imageWriter) WriteHeader(code int) { w.code = code }

func RunAgentImage(id string) {
	task, job, err := model.ClaimAgentImage(id)
	if err != nil {
		return
	}
	defer func() {
		if recover() != nil {
			task.Status = model.TaskStatusFailure
			task.FailReason = "Image processing interrupted. Billing requires reconciliation."
			if err := model.FinishAgentImage(task); err != nil {
				common.SysError(err.Error())
			}
			common.SysError("agent image requires reconciliation: " + id)
		}
	}()
	writer := &imageWriter{header: http.Header{}, code: 200}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", job.Path, bytes.NewReader(job.Payload))
	if err != nil {
		common.SysError(err.Error())
		return
	}
	req.Header.Set("Content-Type", job.ContentType)
	req.RemoteAddr = net.JoinHostPort(job.ClientIP, "0")
	// Execute the existing image handler in-process with a fresh context.
	// No bearer token, cookie or channel credential is persisted in the job.
	engine := gin.New()
	engine.POST(job.Path, middleware.BodyStorageCleanup(), func(c *gin.Context) {
		user, e := model.GetUserCache(job.UserID)
		if e != nil || user.Status != common.UserStatusEnabled {
			agentMediaError(c, 403, "user_disabled", "User unavailable")
			return
		}
		user.WriteContext(c)
		c.Set("id", job.UserID)
		c.Set(common.RequestIdKey, job.RequestID)
		// Price at submission, but select a channel that is open at dispatch.
		if task.SubmitTime > 0 {
			common.SetContextKey(c, constant.ContextKeyRequestReceivedTime, time.Unix(task.SubmitTime, 0))
		}
		c.Set(model.RequestedOutputType, "image")
		c.Set("agent_session_id", "background")
		token, e := model.GetAgentToken(job.UserID)
		if e != nil || token.Id != task.PrivateData.TokenId {
			agentMediaError(c, 403, "token_disabled", "Token unavailable")
			return
		}
		name := task.Properties.OriginModelName
		ok, e := AgentModelAllowed(c, token, name, "openai")
		if e != nil || !ok || middleware.SetupContextForToken(c, token) != nil {
			agentMediaError(c, 403, "model_not_allowed", "Model unavailable")
			return
		}
		group := token.Group
		if group == "" {
			group = user.Group
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	}, middleware.Distribute(), func(c *gin.Context) {
		c.Set(agentImageBillingTask, task)
		Relay(c, types.RelayFormatOpenAIImage)
	})
	engine.ServeHTTP(writer, req)
	var result agentImageResult
	parsed := common.Unmarshal(writer.Bytes(), &result) == nil
	if writer.code >= 200 && writer.code < 300 && parsed && len(result.Data) > 0 {
		// Store the normalized image array only. Upstream usage and auxiliary
		// provider fields are handled by the shared billing path.
		for i, image := range result.Data {
			if image.B64 != "" {
				result.Data[i].URL = ""
			}
		}
		task.Data, _ = common.Marshal(result)
		if task.Properties.OriginModelName == common.HyImageModel {
			var order model.HyImageOrder
			if err := model.DB.Where("request_id = ? AND user_id = ? AND stage = ?", job.RequestID, task.UserId, "complete").First(&order).Error; err != nil {
				common.SysError("agent image settlement unavailable: " + job.RequestID)
				return
			}
			task.Quota = order.Actual
		} else if bc := task.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
			// The shared relay stores the exact target even if consume logging failed.
			if bc.MediaBilling.Status != "settled" {
				bc.MediaBilling.Status = "review"
			}
		} else if logs, err := model.AgentEffectiveLogs(ctx, task.UserId, []string{job.RequestID}); err == nil {
			for _, log := range logs {
				if log.Type == model.LogTypeConsume {
					task.Quota = log.Quota
					break
				}
			}
		}
		task.Status = model.TaskStatusSuccess
	} else {
		task.Status = model.TaskStatusFailure
		task.FailReason = result.Error.Message
		if task.FailReason == "" {
			task.FailReason = fmt.Sprintf("image generation unsuccessful (HTTP %d)", writer.code)
		}
	}
	if err := model.FinishAgentImage(task); err != nil {
		common.SysError("persist agent image: " + err.Error())
		return
	}
}
