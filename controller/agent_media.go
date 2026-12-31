package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func agentMediaError(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": code, "message": message, "type": "invalid_request_error"}})
}

func AgentMediaMode(c *gin.Context) {
	kind := "image"
	if strings.HasSuffix(c.FullPath(), "/videos") {
		kind = "video"
	}
	c.Set(model.RequestedOutputType, kind)
	if v, ok := c.GetQueryArray("sync"); ok {
		if kind != "image" || len(v) != 1 || (v[0] != "true" && v[0] != "false") {
			agentMediaError(c, 400, "invalid_request", "invalid sync parameter")
			return
		}
		if v[0] == "true" {
			c.Set("agent_sync", true)
			return
		}
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(key) == 0 || len(key) > 191 {
		agentMediaError(c, 400, "invalid_request", "Idempotency-Key required")
		return
	}
	c.Request.Header.Del("Idempotency-Key")
	c.Set("agent_key_hash", fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s", c.GetInt("id"), key)))))
}

func AgentMediaSubmit(c *gin.Context) {
	if c.GetBool("agent_sync") {
		c.Request.Header.Del("Idempotency-Key")
		Relay(c, types.RelayFormatOpenAIImage)
		return
	}
	kind := c.GetString(model.RequestedOutputType)
	if kind == "image" && c.ContentType() == gin.MIMEJSON {
		var options struct {
			Stream bool `json:"stream"`
		}
		if err := common.UnmarshalBodyReusable(c, &options); err != nil || options.Stream {
			agentMediaError(c, 400, "invalid_request", "async images require a non-streaming payload")
			return
		}
	}
	if kind == "image" {
		if _, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIImage); err != nil {
			agentMediaError(c, 400, "invalid_request", err.Error())
			return
		}
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		agentMediaError(c, 400, "invalid_request", "invalid payload")
		return
	}
	body, err := storage.Bytes()
	if err != nil {
		agentMediaError(c, 400, "invalid_request", "cannot read request")
		return
	}
	s := model.AgentSubmission{UserID: c.GetInt("id"), KeyHash: c.GetString("agent_key_hash"), Path: c.Request.URL.Path, ContentType: c.GetHeader("Content-Type"), Kind: kind, RequestID: c.GetString(common.RequestIdKey), ClientIP: c.ClientIP()}
	h := sha256.New()
	io.WriteString(h, s.Path)
	if c.ContentType() == gin.MIMEJSON {
		var normalized map[string]any
		if common.Unmarshal(body, &normalized) != nil {
			agentMediaError(c, 400, "invalid_request", "invalid JSON")
			return
		}
		canonical, _ := common.Marshal(normalized)
		h.Write(canonical)
	} else {
		if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
			agentMediaError(c, 400, "invalid_request", "invalid form")
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		fields, _ := common.Marshal(c.Request.MultipartForm.Value)
		h.Write(fields)
		files := map[string][]string{}
		for key, list := range c.Request.MultipartForm.File {
			for _, part := range list {
				f, err := part.Open()
				if err != nil {
					agentMediaError(c, 400, "invalid_request", "invalid file")
					return
				}
				digest := sha256.New()
				_, err = io.Copy(digest, f)
				f.Close()
				if err != nil {
					agentMediaError(c, 400, "invalid_request", "invalid file")
					return
				}
				files[key] = append(files[key], fmt.Sprintf("%x", digest.Sum(nil)))
			}
		}
		manifest, _ := common.Marshal(files)
		h.Write(manifest)
		storage.Seek(0, io.SeekStart)
		c.Request.Body = io.NopCloser(storage)
	}
	s.Digest = fmt.Sprintf("%x", h.Sum(nil))
	var task *model.Task
	if kind == "image" {
		s.TaskID = "img_" + model.GenerateTaskID()
		s.Payload = body
		task = &model.Task{TaskID: s.TaskID, Platform: model.AgentImagePlatform, UserId: s.UserID, ChannelId: common.GetContextKeyInt(c, constant.ContextKeyChannelId), Group: common.GetContextKeyString(c, constant.ContextKeyUsingGroup), Status: model.TaskStatusQueued, Action: s.Path, Progress: "0%", SubmitTime: common.GetTimestamp()}
		if received := common.GetContextKeyTime(c, constant.ContextKeyRequestReceivedTime); !received.IsZero() {
			task.SubmitTime = received.Unix()
		}
		task.Properties.RequestID = s.RequestID
		task.Properties.OriginModelName = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
		task.PrivateData.TokenId = c.GetInt("token_id")
		if pricing := billing_setting.MediaPricingFor(task.Properties.OriginModelName); pricing != nil {
			at := time.Unix(task.SubmitTime, 0)
			quote := helper.MediaQuote(*pricing, billing_setting.MatchTimePrice(task.Properties.OriginModelName, at))
			quote.Status = "queued"
			task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: task.Properties.OriginModelName, MediaBilling: quote}
		}
	}
	created, err := s.Reserve(task)
	if err != nil {
		agentMediaError(c, 500, "storage_error", "cannot save submission")
		return
	}
	if !created {
		var prior model.AgentSubmission
		if model.DB.Omit("payload").Where("key_hash = ? AND user_id = ?", s.KeyHash, s.UserID).First(&prior).Error != nil {
			agentMediaError(c, 500, "storage_error", "cannot find submission")
			return
		}
		if prior.Digest != s.Digest {
			agentMediaError(c, 409, "idempotency_conflict", "key already used for another payload")
			return
		}
		previous, err := model.AgentMediaTask(s.UserID, prior.TaskID, kind)
		if err != nil || prior.TaskID == "" {
			c.Header("Retry-After", "3")
			agentMediaError(c, 409, "submission_in_progress", "submission awaiting confirmation")
			return
		}
		c.JSON(200, agentTaskView(previous, kind))
		return
	}
	if kind == "video" {
		if err := normalizeAgentVideo(c, body); err != nil {
			model.DB.Delete(&s)
			agentMediaError(c, 400, "invalid_request", err.Error())
			return
		}
		c.Set("agent_video_receipt", s.KeyHash)
		RelayTask(c)
		if code := c.Writer.Status(); code >= 400 && code < 500 && code != 408 {
			model.DB.Where("key_hash = ? AND task_id = ?", s.KeyHash, "").Delete(&model.AgentSubmission{})
		}
		return
	}
	c.Set("agent_queued", true)
	c.Header("Location", "/api/agent/v1/images/tasks/"+task.TaskID)
	c.JSON(202, agentTaskView(task, "image"))
	select {
	case imageWake <- struct{}{}:
	default:
	}
}

type agentImageResult struct {
	Data []struct {
		URL string `json:"url"`
		B64 string `json:"b64_json"`
	} `json:"data"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func agentTaskView(t *model.Task, kind string) gin.H {
	results := []gin.H{}
	metadata := gin.H{"output_type": kind, "billing_status": "reserved", "delivery_status": "pending"}
	if kind == "image" && (t.Status == model.TaskStatusQueued || t.Status == model.TaskStatusInProgress) {
		metadata["billing_status"] = "pending"
	}
	status := t.Status.ToVideoStatus()
	if t.Status == model.TaskStatusNotStart || t.Status == model.TaskStatusUnknown {
		status = "in_progress"
	}
	if t.Status == model.TaskStatusSuccess {
		metadata["billing_status"] = "settled"
		metadata["delivery_status"] = "ready"
		if kind == "image" {
			var data agentImageResult
			_ = common.Unmarshal(t.Data, &data)
			for i := range data.Data {
				results = append(results, gin.H{"index": i, "role": "image", "content_path": fmt.Sprintf("/api/agent/v1/images/tasks/%s/content?index=%d", t.TaskID, i)})
			}
		} else {
			results = append(results, gin.H{"index": 0, "role": "video", "content_path": "/api/agent/v1/videos/" + t.TaskID + "/content"})
		}
	}
	if bc := t.PrivateData.BillingContext; bc != nil && bc.MediaBilling != nil {
		switch bc.MediaBilling.Status {
		case "review":
			metadata["billing_status"] = "reconciling"
		case "refunded":
			metadata["billing_status"] = "refunded"
		}
	}
	metadata["results"] = results
	object := "image.task"
	if kind == "video" {
		object = "video"
	}
	out := gin.H{"id": t.TaskID, "object": object, "model": t.Properties.OriginModelName, "status": status, "created_at": t.SubmitTime, "metadata": metadata}
	if t.FinishTime > 0 {
		out["completed_at"] = t.FinishTime
	}
	if p, err := strconv.Atoi(strings.TrimSuffix(t.Progress, "%")); err == nil {
		out["progress"] = p
	}
	if t.Status == model.TaskStatusFailure {
		if t.Platform == volcNativeTaskPlatform && t.FailReason == volcNativeCancelReason {
			out["status"] = "cancelled"
			metadata["billing_status"] = "refunded"
			return out
		}
		metadata["billing_status"] = "reconciling"
		out["error"] = gin.H{"code": "generation_failed", "message": t.FailReason}
	}
	return out
}

func AgentMediaRead(c *gin.Context) {
	kind := "image"
	if strings.Contains(c.FullPath(), "/videos/") {
		kind = "video"
	}
	task, err := model.AgentMediaTask(c.GetInt("id"), c.Param("task_id"), kind)
	if err != nil {
		agentMediaError(c, 404, "task_not_found", "Task not found")
		return
	}
	c.Set("agent_media_read", true)
	c.Header("Cache-Control", "private, no-store")
	switch {
	case strings.HasSuffix(c.FullPath(), "/cancel"):
		if task.Platform == volcNativeTaskPlatform && task.FailReason == volcNativeCancelReason {
			c.JSON(200, agentTaskView(task, kind))
			return
		}
		if task.Status == model.TaskStatusFailure || task.Status == model.TaskStatusSuccess {
			agentMediaError(c, 409, "task_terminal", "Task already finished")
			return
		}
		if task.Platform == volcNativeTaskPlatform {
			c.Set("agent_cancel", true)
			RelayVolcNativeTaskDelete(c)
			return
		}
		agentMediaError(c, 409, "cancel_not_supported", "Upstream cancellation unavailable. Generation and billing continue.")
	case strings.HasSuffix(c.FullPath(), "/content-info"):
		GetVideoContentInfo(c)
	case strings.HasSuffix(c.FullPath(), "/content"):
		index, e := strconv.Atoi(c.DefaultQuery("index", "0"))
		if e != nil || index < 0 {
			agentMediaError(c, 400, "invalid_request", "invalid index")
			return
		}
		if task.Status != model.TaskStatusSuccess {
			agentMediaError(c, 409, "task_not_ready", "Task not ready")
			return
		}
		if kind == "video" {
			if index != 0 {
				agentMediaError(c, 404, "content_not_found", "invalid index")
				return
			}
			VideoProxy(c)
			return
		}
		var result agentImageResult
		if common.Unmarshal(task.Data, &result) != nil || index >= len(result.Data) {
			agentMediaError(c, 404, "content_not_found", "invalid index")
			return
		}
		item := result.Data[index]
		encoded := item.B64
		if encoded == "" && strings.HasPrefix(item.URL, "data:image/") {
			_, encoded, _ = strings.Cut(item.URL, ",")
		}
		if encoded == "" && strings.HasPrefix(item.URL, "https://") {
			data, e := service.GetFileBase64FromUrl(c, item.URL, "Agent image")
			if e != nil {
				agentMediaError(c, 502, "delivery_failed", "Unable to retrieve image")
				return
			}
			encoded = data.Base64Data
		}
		raw, e := base64.StdEncoding.DecodeString(encoded)
		mime := http.DetectContentType(raw)
		if e != nil || !strings.HasPrefix(mime, "image/") {
			agentMediaError(c, 502, "delivery_failed", "Invalid upstream image")
			return
		}
		c.Header("Content-Type", mime)
		http.ServeContent(c.Writer, c.Request, "image", time.Time{}, bytes.NewReader(raw))
	default:
		c.JSON(200, agentTaskView(task, kind))
	}
}
