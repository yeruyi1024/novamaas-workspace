package controller

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func AgentSessionMetadata(c *gin.Context) {
	var body struct {
		SessionID string  `json:"sessionId"`
		Title     *string `json:"title"`
		Revision  *int64  `json:"revision"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || strings.TrimSpace(body.SessionID) == "" || utf8.RuneCountInString(body.SessionID) > 180 || body.Title == nil || len(*body.Title) > 65535 || body.Revision == nil || *body.Revision < 0 {
		agentFailure(c, 400, 40000, "Invalid session metadata")
		return
	}
	session := model.AgentSession{UserID: c.GetInt("id"), SessionID: body.SessionID, Title: *body.Title, Revision: *body.Revision}
	if err := session.SyncTitle(); err != nil {
		agentFailure(c, 500, 50000, "Session metadata unavailable")
		return
	}
	agentSuccess(c, gin.H{})
}

var agentTraceID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func AgentTraceUsage(c *gin.Context) {
	traceID := c.Param("traceId")
	since, err := strconv.ParseInt(c.Query("since"), 10, 64)
	if err != nil || since < 0 || !agentTraceID.MatchString(traceID) {
		agentFailure(c, 400, 40000, "Invalid trace ID or since")
		return
	}
	ids := strings.FieldsFunc(c.Query("mediaTaskIds"), func(r rune) bool { return r == ',' })
	usage, err := service.AgentTraceUsage(c.Request.Context(), c.GetInt("id"), traceID, since, ids)
	if err != nil {
		agentFailure(c, 500, 50000, "Trace usage unavailable")
		return
	}
	agentSuccess(c, usage)
}
