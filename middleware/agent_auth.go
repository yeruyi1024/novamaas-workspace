package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AgentAuth accepts only desktop access tokens, never dashboard cookies or API keys.
func AgentAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		scheme, raw, ok := strings.Cut(c.GetHeader("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40100, "message": "Agent login required"})
			return
		}
		identity, err := service.ParseAgentAccessToken(raw)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40101, "message": "Invalid or expired access token"})
			return
		}
		session, user, err := service.ValidateLoginSession(identity)
		if err != nil && !errors.Is(err, service.ErrLoginSessionRevoked) && !errors.Is(err, gorm.ErrRecordNotFound) {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 50000, "message": "Session service unavailable"})
			return
		}
		if err != nil || session.LoginMethod != service.AgentLoginMethod {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40100, "message": "Invalid session"})
			return
		}
		user.WriteContext(c)
		c.Set("id", identity.UserID)
		c.Set("agent_session_id", identity.SessionID)
		c.Next()
	}
}
