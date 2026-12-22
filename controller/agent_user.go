package controller

import (
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func AgentProfile(c *gin.Context) {
	profile, err := service.GetAgentProfile(c.GetInt("id"))
	if err != nil {
		agentAuthError(c, err)
		return
	}
	agentSuccess(c, profile)
}

func AgentUserQuota(c *gin.Context) {
	snapshot, err := service.GetAgentAccountSnapshot(c.GetInt("id"))
	if err != nil {
		agentAuthError(c, err)
		return
	}
	agentSuccess(c, snapshot.Quota)
}

func AgentProfileSummary(c *gin.Context) {
	snapshot, err := service.GetAgentAccountSnapshot(c.GetInt("id"))
	if err != nil {
		agentAuthError(c, err)
		return
	}
	agentSuccess(c, snapshot.Summary)
}
