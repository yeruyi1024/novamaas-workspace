package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AgentAuth accepts only desktop access tokens, never dashboard cookies or API keys.
func AgentAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.FullPath(), "/api/proxy/") || strings.HasPrefix(c.FullPath(), "/api/agent/v1/") && !strings.HasSuffix(c.FullPath(), "/models") {
			c.Header("X-Lobster-Trace-Id", c.GetString(common.RequestIdKey))
		}
		scheme, raw, ok := strings.Cut(c.GetHeader("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			abortAgentAuth(c, http.StatusUnauthorized, 40100, "Agent login required")
			return
		}
		identity, err := service.ParseAgentAccessToken(raw)
		if err != nil {
			abortAgentAuth(c, http.StatusUnauthorized, 40101, "Invalid or expired access token")
			return
		}
		session, user, err := service.ValidateLoginSession(identity)
		if err != nil && !errors.Is(err, service.ErrLoginSessionRevoked) && !errors.Is(err, gorm.ErrRecordNotFound) {
			abortAgentAuth(c, http.StatusInternalServerError, 50000, "Session service unavailable")
			return
		}
		if err != nil || session.LoginMethod != service.AgentLoginMethod {
			abortAgentAuth(c, http.StatusUnauthorized, 40100, "Invalid session")
			return
		}
		user.WriteContext(c)
		c.Set("id", identity.UserID)
		c.Set("agent_session_id", identity.SessionID)
		c.Next()
	}
}

func abortAgentAuth(c *gin.Context, status, code int, message string) {
	if strings.HasPrefix(c.FullPath(), "/api/proxy/") || strings.HasPrefix(c.FullPath(), "/api/agent/v1/") && !strings.HasSuffix(c.FullPath(), "/models") {
		AbortAgentRelay(c, status, message)
		return
	}
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message})
}

func AbortAgentRelay(c *gin.Context, status int, message string) {
	abortWithOpenAiMessage(c, status, message)
}
