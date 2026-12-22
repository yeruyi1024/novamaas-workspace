package controller

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

var agentTraceParent = regexp.MustCompile(`^00-([a-f0-9]{32})-([a-f0-9]{16})-[a-f0-9]{2}$`)

func PrepareAgentRelay(c *gin.Context) {
	var req middleware.ModelRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil || req.Model == "" {
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			middleware.AbortAgentRelay(c, http.StatusRequestEntityTooLarge, "Request too large")
			return
		}
		middleware.AbortAgentRelay(c, http.StatusBadRequest, "Invalid request or missing model")
		return
	}
	token, err := model.GetOrCreateAgentToken(c.GetInt("id"))
	if err != nil {
		middleware.AbortAgentRelay(c, 500, "Agent token unavailable")
		return
	}
	format := "openai"
	if c.FullPath() == "/api/proxy/v1/messages" {
		format = "anthropic"
	}
	allowed, err := AgentModelAllowed(c, token, req.Model, format)
	if err != nil {
		middleware.AbortAgentRelay(c, 500, "Model access check failed")
		return
	}
	if !allowed {
		middleware.AbortAgentRelay(c, 403, "Model or protocol unavailable for this Agent token")
		return
	}
	if err := middleware.SetupContextForToken(c, token); err != nil {
		middleware.AbortAgentRelay(c, 500, "Agent token unavailable")
		return
	}
	group := token.Group
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)

	record := model.AgentRequest{UserID: token.UserId, TokenID: token.Id, ModelName: req.Model, RequestID: c.GetString(common.RequestIdKey)}
	if parts := agentTraceParent.FindStringSubmatch(c.GetHeader("traceparent")); parts != nil && parts[1] != "00000000000000000000000000000000" && parts[2] != "0000000000000000" {
		record.TraceID = parts[1]
	}
	for header, field := range map[string]*string{"X-Lobster-Session-Id": &record.SessionID, "X-Lobster-Turn-Id": &record.TurnID, "X-Lobster-Model-Preset": &record.ModelPreset} {
		if value := c.GetHeader(header); utf8.ValidString(value) && utf8.RuneCountInString(value) <= 180 {
			*field = value
		}
	}
	if err := record.Start(); err != nil {
		logger.LogError(c, "Agent request tracking failed "+record.RequestID+": "+err.Error())
	} else {
		defer func() {
			if err := record.Finish(c.GetBool("agent_relay_success") && c.Writer.Status() < 400); err != nil {
				logger.LogError(c, "Agent request completion failed "+record.RequestID+": "+err.Error())
			}
		}()
	}

	// Adapters see the native path. Outer access logging retains the desktop route.
	original := c.Request.URL
	native := *original
	native.Path = strings.TrimPrefix(original.Path, "/api/proxy")
	native.RawPath = ""
	query := native.Query()
	query.Del("key")
	query.Del("api_key")
	native.RawQuery = query.Encode()
	c.Request.URL = &native
	defer func() { c.Request.URL = original }()
	for _, name := range []string{"Authorization", "Cookie", "X-Api-Key", "X-Goog-Api-Key", "X-Lobster-User-Message", "X-Lobster-Session-Id", "X-Lobster-Turn-Id", "X-Lobster-Model-Preset", "New-Api-User"} {
		c.Request.Header.Del(name)
	}
	c.Next()
}
