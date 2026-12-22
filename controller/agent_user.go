package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func agentSuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": data})
}

func agentFailure(c *gin.Context, status, code int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message})
}

func AgentProfile(c *gin.Context) {
	profile, err := service.GetAgentProfile(c.GetInt("id"))
	if err != nil {
		agentFailure(c, http.StatusInternalServerError, 50000, "读取用户资料失败")
		return
	}
	agentSuccess(c, profile)
}

func AgentQuota(c *gin.Context) {
	snapshot, err := service.GetAgentAccountSnapshot(c.GetInt("id"))
	if err != nil {
		agentFailure(c, http.StatusInternalServerError, 50000, "读取账户额度失败")
		return
	}
	agentSuccess(c, snapshot.Quota)
}

func AgentProfileSummary(c *gin.Context) {
	snapshot, err := service.GetAgentAccountSnapshot(c.GetInt("id"))
	if err != nil {
		agentFailure(c, http.StatusInternalServerError, 50000, "读取账户摘要失败")
		return
	}
	agentSuccess(c, snapshot.Summary)
}
