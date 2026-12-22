package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func agentProfile(user *model.User) gin.H {
	nickname := user.DisplayName
	if nickname == "" {
		nickname = user.Username
	}
	id := strconv.Itoa(user.Id)
	return gin.H{"yid": id, "userId": id, "nickname": nickname, "avatarUrl": nil, "accountMode": "personal"}
}

func AgentProfile(c *gin.Context) {
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	profile := agentProfile(user)
	profile["id"] = user.Id
	profile["status"] = user.Status
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": profile})
}

func AgentUserQuota(c *gin.Context) {
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	quota, err := service.AgentQuota(user)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": quota})
}

func AgentProfileSummary(c *gin.Context) {
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	quota, err := service.AgentQuota(user)
	if err != nil {
		agentAuthError(c, err)
		return
	}
	profile := agentProfile(user)
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{
		"id": user.Id, "nickname": profile["nickname"], "avatarUrl": profile["avatarUrl"],
		"totalCreditsRemaining": quota.CreditsRemaining, "creditItems": quota.CreditItems,
	}})
}

func AgentCatalogUnavailable(c *gin.Context) {
	c.JSON(http.StatusNotFound, gin.H{"code": 40400, "message": "Desktop model catalog is not available"})
}
