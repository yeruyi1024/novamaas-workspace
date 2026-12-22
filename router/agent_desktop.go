package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// Register independently of /models AdminAuth and /user dashboard sessions.
// The desktop middleware must abort invalid sessions and set the verified id.
func setAgentDesktopRoutes(api *gin.RouterGroup, desktopAuth gin.HandlerFunc) {
	api.GET("/models/pricing-catalog", func(c *gin.Context) {
		if !middleware.IsPricingPublic() {
			c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"textModels": []any{}, "imageModels": []any{}, "videoModels": []any{}}})
			return
		}
		controller.AgentPricingCatalog(c)
	})
	private := api.Group("", middleware.DisableCache())
	if desktopAuth != nil {
		private.Use(desktopAuth)
	}
	private.Use(func(c *gin.Context) {
		if desktopAuth == nil || c.GetInt("id") <= 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 40100, "message": "需要有效的桌面登录凭证"})
		}
	})
	private.GET("/user/profile", controller.AgentProfile)
	private.GET("/user/quota", controller.AgentQuota)
	private.GET("/user/profile-summary", controller.AgentProfileSummary)
	private.GET("/models/available", controller.AgentAvailableModels)
	private.POST("/models/:modelId/resolve", middleware.AnonymousRequestBodyLimit(), controller.AgentResolvePreset)
}
