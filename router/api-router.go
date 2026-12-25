package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression, gzip.WithExcludedPaths([]string{
		"/api/supplier-test/runs",
		"/supplier-test/runs",
	})))
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	apiRouter.Use(middleware.GlobalAPIRateLimit())
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()
	{
		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.GET("/pdf-branding/operating-logo", middleware.UserAuth(), controller.GetPDFOperatingLogo)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/status/test", middleware.AdminAuth(), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		apiRouter.GET("/docs", middleware.DisableCache(), middleware.HeaderNavModuleAuth("docs"), controller.GetAPIDocumentation)
		apiRouter.GET("/docs/admin", middleware.DisableCache(), middleware.HeaderNavModuleAuth("docs"), middleware.AdminAuth(), controller.GetAdminDocumentation)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.HeaderNavModuleAuth("pricing"), controller.GetPricing)
		perfMetricsRoute := apiRouter.Group("/perf-metrics")
		perfMetricsRoute.Use(middleware.HeaderNavModulePublicOrUserAuth("pricing"))
		{
			perfMetricsRoute.GET("/summary", controller.GetPerfMetricsSummary)
			perfMetricsRoute.GET("", controller.GetPerfMetrics)
		}
		apiRouter.GET("/rankings", middleware.HeaderNavModuleAuth("rankings"), controller.GetRankings)
		apiRouter.GET("/verification", middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard
		apiRouter.POST("/oauth/state", middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), anonymousRequestBodyLimit, controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.EmailBind)
		apiRouter.POST("/oauth/wechat-web/start", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.WeChatWebLoginStart)
		apiRouter.GET("/oauth/wechat-web", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.WeChatWebLogin)
		// Non-standard OAuth (WeChat, Telegram) - keep original routes
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLogin)
		apiRouter.POST("/oauth/telegram/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramBindStart)
		apiRouter.GET("/oauth/telegram/bind/:flow_token", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramBind)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/agent/authorize", middleware.UserAuth(), middleware.UserCriticalRateLimit("agent-authorize"), middleware.DisableCache(), anonymousRequestBodyLimit, controller.AgentAuthorize)
		agentConsole := apiRouter.Group("/agent", middleware.UserAuth(), middleware.DisableCache())
		agentConsole.GET("/overview", controller.AgentOverview)
		agentConsole.GET("/usage", controller.AgentUsage)
		agentSettings := apiRouter.Group("/agent/settings", middleware.UserAuth(), middleware.DisableCache(), anonymousRequestBodyLimit)
		agentSettings.POST("/ensure", controller.EnsureAgentSettings)
		agentSettings.PUT("", controller.UpdateAgentSettings)
		agentAuth := apiRouter.Group("/auth", middleware.DisableCache(), anonymousRequestBodyLimit)
		agentAuth.POST("/exchange", middleware.ScopedCriticalRateLimit("agent-exchange"), controller.AgentExchange)
		agentAuth.POST("/refresh", middleware.ScopedCriticalRateLimit("agent-refresh"), controller.AgentRefresh)
		agentAuth.POST("/logout", middleware.AgentAuth(), middleware.UserCriticalRateLimit("agent-logout"), controller.AgentLogout)

		// Register desktop endpoints explicitly. Otherwise /user/:id and /models/:id
		// require admin credentials and a valid desktop session enters a refresh loop.
		agentUser := apiRouter.Group("/user", middleware.AgentAuth(), middleware.DisableCache())
		agentUser.GET("/profile", controller.AgentProfile)
		agentUser.GET("/quota", controller.AgentUserQuota)
		agentUser.GET("/profile-summary", controller.AgentProfileSummary)

		apiRouter.GET("/usage/llm-traces/:traceId", middleware.AgentAuth(), middleware.DisableCache(), controller.AgentTraceUsage)
		apiRouter.POST("/usage/session-metadata", middleware.AgentAuth(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.AgentSessionMetadata)
		apiRouter.GET("/models/available", middleware.AgentAuth(), middleware.DisableCache(), controller.AgentAvailableModels)
		apiRouter.GET("/models/pricing-catalog", controller.AgentPricingCatalog)
		apiRouter.POST("/models/:modelId/resolve", middleware.AgentAuth(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.AgentResolvePreset)

		miniAuthRoute := apiRouter.Group("/mini/auth")
		miniAuthRoute.Use(middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit)
		{
			miniAuthRoute.POST("/login", controller.MiniAppLogin)
			miniAuthRoute.POST("/password", controller.MiniAppPasswordLogin)
			miniAuthRoute.POST("/phone", controller.MiniAppPhoneLogin)
			miniAuthRoute.POST("/sms/code", controller.SendSMSLoginCode)
			miniAuthRoute.POST("/sms", controller.SMSLogin)
			miniAuthRoute.POST("/sms/mfa/code", controller.SendSMSMFACode)
			miniAuthRoute.POST("/sms/mfa", controller.SMSMFALogin)
			miniAuthRoute.POST("/bind", controller.MiniAppBind)
			miniAuthRoute.POST("/register", controller.MiniAppRegister)
			miniAuthRoute.POST("/verification", middleware.EmailVerificationRateLimit(), controller.MiniAppSendEmailVerification)
			miniAuthRoute.POST("/refresh", controller.MiniAppRefresh)
			miniAuthRoute.POST("/logout", controller.MiniAppLogout)
		}

		miniProtectedRoute := apiRouter.Group("/mini")
		miniProtectedRoute.Use(middleware.UserAuth(), middleware.DisableCache())
		{
			miniProtectedRoute.POST("/security/verify", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.MiniAppVerifySecurity)
			miniProtectedRoute.POST("/token/:id/key", middleware.CriticalRateLimit(), controller.MiniAppGetTokenKey)
		}

		apiRouter.POST("/stripe/webhook", anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.UniversalVerify)

		billingRoute := apiRouter.Group("/billing", middleware.UserAuth(), middleware.DisableCache())
		{
			billingRoute.GET("/day", controller.BillingDay)
			billingRoute.GET("/usage-details", controller.BillingUsageDetails)
			billingRoute.GET("/account", controller.BillingAccount)
			billingRoute.PUT("/account", middleware.CriticalRateLimit(), controller.UpdateBillingAccount)
			billingRoute.GET("/statements", controller.ListBillingStatements)
			billingRoute.GET("/statements/:statement_id", controller.GetBillingStatement)
			billingRoute.POST("/statements/:statement_id/actions", middleware.CriticalRateLimit(), controller.ActOnBillingStatement)
			billingRoute.GET("/statements/:statement_id/files/:kind/:ordinal", controller.DownloadBillingArtifact)
			billingAdmin := billingRoute.Group("/admin", middleware.AdminAuth())
			billingAdmin.GET("/accounts", controller.SearchBillingAccounts)
			billingAdmin.GET("/hy-images", middleware.RequirePermission(authz.FinancialAccountingView), controller.ListHyImageOrders)
			billingAdmin.POST("/hy-images/:request_id/:action", middleware.RequirePermission(authz.FinancialAccountingView), middleware.RootAuth(), middleware.CriticalRateLimit(), controller.ReviewHyImageOrder)
			billingAdmin.GET("/usage-audit/keys", middleware.RequirePermission(authz.FinancialAccountingView), controller.SearchUsageAuditKeys)
			billingAdmin.POST("/usage-audit", middleware.RequirePermission(authz.FinancialAccountingView), middleware.CriticalRateLimit(), controller.QueryUsageAudit)
			billingAdmin.POST("/usage-audit/pdf", middleware.RequirePermission(authz.FinancialAccountingView), middleware.CriticalRateLimit(), controller.DownloadUsageAuditPDF)
			billingAdmin.GET("/preview", controller.BillingMonthPreview)
			billingAdmin.GET("/storage-profiles", controller.BillingStorageProfiles)
			billingAdmin.POST("/reviewed-debits", middleware.CriticalRateLimit(), controller.ReviewedBillingDebits)
			billingAdmin.GET("/history-review", controller.ReviewBillingHistory)
			billingAdmin.GET("/history-imports", controller.ListBillingHistoryImports)
			billingAdmin.POST("/history-imports", controller.ConfirmBillingHistoryImport)
			billingAdmin.GET("/history-imports/:import_id/source", controller.DownloadBillingHistorySource)
			billingAdmin.POST("/statements", middleware.CriticalRateLimit(), controller.CreateBillingStatement)
			billingCorrection := billingAdmin.Group("/corrections", middleware.RequirePermission(authz.FinancialAccountingView))
			billingCorrection.GET("/groups", controller.BillingCorrectionGroups)
			billingCorrection.GET("", controller.ListBillingCorrections)
			billingCorrection.GET("/:correction_id", controller.GetBillingCorrection)
			billingCorrection.POST("/preview", middleware.RootAuth(), middleware.CriticalRateLimit(), controller.PreviewBillingCorrection)
			billingCorrection.POST("/:correction_id/actions", middleware.RootAuth(), middleware.CriticalRateLimit(), controller.ActOnBillingCorrection)
		}
		financialAccountingRoute := apiRouter.Group(
			"/financial-accounting",
			middleware.UserAuth(),
			middleware.RequirePermission(authz.FinancialAccountingView),
			middleware.DisableCache(),
		)
		{
			financialAccountingRoute.GET("/summary", controller.GetCostAccountingSummary)
			financialAccountingRoute.POST("/backfill", middleware.RootAuth(), controller.BackfillCostAccounting)
			financialAccountingRoute.POST("/reprice", middleware.RootAuth(), controller.RepriceCostAccounting)
		}
		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/auth/refresh", middleware.SessionCookieOriginGuard(), middleware.ScopedCriticalRateLimit("web-refresh"), middleware.DisableCache(), controller.RefreshAuth)
			userRoute.POST("/auth/logout", middleware.SessionCookieOriginGuard(), middleware.ScopedCriticalRateLimit("web-logout"), middleware.DisableCache(), controller.AuthLogout)
			userRoute.POST("/register", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.POST("/login", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/login/sms/code", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.SendSMSLoginCode)
			userRoute.POST("/login/sms", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.SMSLogin)
			userRoute.POST("/login/sms/mfa/code", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.SendSMSMFACode)
			userRoute.POST("/login/sms/mfa", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.SMSMFALogin)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.POST("/epay/notify", anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/epay/notify", controller.EpayNotify)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.UserAuth())
			{
				selfRoute.GET("/sessions", middleware.DisableCache(), controller.GetLoginSessions)
				selfRoute.DELETE("/sessions/:sid", middleware.DisableCache(), controller.DeleteLoginSession)
				selfRoute.POST("/sessions/revoke-others", middleware.DisableCache(), controller.RevokeOtherLoginSessions)
				selfRoute.GET("/login-notice", middleware.DisableCache(), controller.GetLoginNotice)
				selfRoute.POST("/login-notice/acknowledge", middleware.DisableCache(), controller.AcknowledgeLoginNotice)
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.GET("/self/phone", controller.PhoneBindingStatus)
				selfRoute.GET("/self/wechat-miniapp", controller.WeChatBindingStatus)
				selfRoute.GET("/self/wechat-miniapp/avatar", controller.WeChatAvatar)
				selfRoute.POST("/self/wechat-miniapp/profile", middleware.CriticalRateLimit(), controller.UpdateWeChatProfile)
				selfRoute.POST("/self/wechat-miniapp/unbind", middleware.CriticalRateLimit(), controller.UnbindWeChat)
				selfRoute.POST("/self/phone/security/code", middleware.CriticalRateLimit(), controller.PhoneSecurityCode)
				selfRoute.POST("/self/phone/security/verify", middleware.CriticalRateLimit(), controller.PhoneSecurityVerify)
				selfRoute.POST("/self/phone/code", middleware.CriticalRateLimit(), controller.SendPhoneBindingCode)
				selfRoute.POST("/self/phone/bind", middleware.CriticalRateLimit(), controller.ConfirmPhoneBinding)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.GET("/playground/media", controller.GetPlaygroundMedia)
				selfRoute.PUT("/self", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.UpdateSelf)
				selfRoute.DELETE("/self", controller.DeleteSelf)
				selfRoute.GET("/token", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), middleware.DisableCache(), controller.GenerateAccessToken)
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", middleware.DisableCache(), controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", middleware.DisableCache(), controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", middleware.DisableCache(), controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", middleware.DisableCache(), controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", middleware.DisableCache(), controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/waffo/amount", controller.RequestWaffoAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/waffo-pancake/amount", controller.RequestWaffoPancakeAmount)
				selfRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPancakePay)
				selfRoute.POST("/aff_transfer", middleware.UserCriticalRateLimit("aff-transfer"), controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", middleware.DisableCache(), controller.Setup2FA)
				selfRoute.POST("/2fa/enable", middleware.DisableCache(), controller.Enable2FA)
				selfRoute.POST("/2fa/disable", middleware.DisableCache(), controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", middleware.DisableCache(), controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", controller.GetAllUsers)
				adminRoute.GET("/topup", controller.GetAllTopUps)
				adminRoute.POST("/topup/complete", controller.AdminCompleteTopUp)
				adminRoute.GET("/search", controller.SearchUsers)
				adminRoute.GET("/:id/oauth/bindings", controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", controller.UnbindCustomOAuthByAdmin)
				adminRoute.DELETE("/:id/bindings/:binding_type", controller.AdminClearUserBinding)
				adminRoute.GET("/:id", controller.GetUser)
				adminRoute.GET("/:id/phone", controller.PhoneBindingStatus)
				adminRoute.GET("/:id/wechat-miniapp", controller.WeChatBindingStatus)
				adminRoute.GET("/:id/wechat-miniapp/avatar", controller.WeChatAvatar)
				adminRoute.POST("/:id/wechat-miniapp/unbind", middleware.CriticalRateLimit(), controller.UnbindWeChat)
				adminRoute.POST("/:id/phone/code", middleware.CriticalRateLimit(), controller.SendPhoneBindingCode)
				adminRoute.POST("/:id/phone/bind", middleware.CriticalRateLimit(), controller.ConfirmPhoneBinding)
				adminRoute.POST("/phone/code", middleware.CriticalRateLimit(), controller.SendUserMutationPhoneCode)
				adminRoute.POST("/", controller.CreateUser)
				adminRoute.POST("/manage", controller.ManageUser)
				adminRoute.PUT("/", controller.UpdateUser)
				adminRoute.DELETE("/:id", controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", controller.AdminResetPasskey)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", controller.AdminDisable2FA)
			}
		}

		// Subscription billing (plans, purchase, admin management)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/plans", controller.GetSubscriptionPlans)
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/balance/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestBalancePay)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestWaffoPancakePay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)
			subscriptionAdminRoute.POST("/plans/:id/subscriptions/reset", controller.AdminResetPlanSubscriptions)

			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/users/:id/subscriptions/reset", controller.AdminResetUserSubscriptionsByPlan)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.GET("/sms", controller.GetSMSOptions)
			optionRoute.PUT("/sms", controller.SaveSMSOptions)
			optionRoute.POST("/payment_compliance", controller.ConfirmPaymentCompliance)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.GET("/waffo-pancake/catalog", controller.ListWaffoPancakeCatalog)
			optionRoute.POST("/waffo-pancake/pair", controller.CreateWaffoPancakePair)
			optionRoute.POST("/waffo-pancake/save", controller.SaveWaffoPancake)
			optionRoute.POST("/waffo-pancake/subscription-product", controller.CreateWaffoPancakeSubscriptionProduct)
			optionRoute.GET("/waffo-pancake/subscription-product-options", controller.ListWaffoPancakeSubscriptionProductOptions)
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		storageRoute := apiRouter.Group("/storage")
		storageRoute.Use(middleware.RootAuth())
		{
			storageRoute.GET("/profiles", controller.ListStorageProfiles)
			storageRoute.GET("/profiles/:id", controller.GetStorageProfile)
			storageRoute.POST("/profiles", controller.CreateStorageProfile)
			storageRoute.PUT("/profiles/:id", controller.UpdateStorageProfile)
			storageRoute.DELETE("/profiles/:id", controller.DeleteStorageProfile)
			storageRoute.POST("/profiles/test", controller.TestStorageProfileInput)
			storageRoute.POST("/profiles/:id/test", controller.TestSavedStorageProfile)
			storageRoute.GET("/policies/request-snapshots", controller.GetRequestSnapshotStoragePolicy)
			storageRoute.PUT("/policies/request-snapshots", controller.UpdateRequestSnapshotStoragePolicy)
			storageRoute.GET("/request-snapshots/status", controller.GetRequestSnapshotStatus)
			storageRoute.POST("/request-snapshots/migrate", controller.StartRequestSnapshotMigration)
			storageRoute.POST("/request-snapshots/cleanup", controller.StartRequestSnapshotDatabaseCleanup)
			storageRoute.GET("/policies/relay-media-temp", controller.GetRelayMediaStoragePolicy)
			storageRoute.PUT("/policies/relay-media-temp", controller.UpdateRelayMediaStoragePolicy)
			storageRoute.GET("/policies/asset-library", controller.GetAssetLibraryStoragePolicy)
			storageRoute.PUT("/policies/asset-library", controller.UpdateAssetLibraryStoragePolicy)
		}
		assetLibraryRoute := apiRouter.Group("/asset-library")
		assetLibraryRoute.Use(middleware.TokenOrUserAuth(), middleware.DisableCache())
		{
			assetLibraryRoute.GET("/groups", controller.ListAssetGroups)
			assetLibraryRoute.POST("/groups", controller.CreateAssetGroup)
			assetLibraryRoute.PUT("/groups/:id", controller.UpdateAssetGroup)
			assetLibraryRoute.DELETE("/groups/:id", controller.DeleteAssetGroup)
			assetLibraryRoute.GET("/assets", controller.ListMediaAssets)
			assetLibraryRoute.GET("/assets/summary", controller.SummarizeMediaAssets)
			assetLibraryRoute.POST("/assets", controller.UploadMediaAsset)
			assetLibraryRoute.POST("/assets/previews", controller.PreviewMediaAssets)
			assetLibraryRoute.POST("/assets/batch-delete", controller.BatchDeleteMediaAssets)
			assetLibraryRoute.POST("/assets/batch-delete-by-filter", controller.BatchDeleteMediaAssetsByFilter)
			assetLibraryRoute.GET("/assets/:id/preview", controller.GetMediaAssetPreview)
			assetLibraryRoute.DELETE("/assets/:id", controller.DeleteMediaAsset)
		}
		assetAccessKeyRoute := apiRouter.Group("/asset-library/access-keys")
		assetAccessKeyRoute.Use(middleware.UserAuth(), middleware.DisableCache())
		{
			assetAccessKeyRoute.GET("", controller.ListAssetAccessKeys)
			assetAccessKeyRoute.POST("", middleware.CriticalRateLimit(), controller.CreateAssetAccessKey)
			assetAccessKeyRoute.DELETE("/:id", middleware.CriticalRateLimit(), controller.DeleteAssetAccessKey)
		}
		systemWebhookRoute := apiRouter.Group("/webhooks/system")
		apiRouter.GET("/webhooks/capabilities", middleware.UserAuth(), middleware.DisableCache(), controller.GetWebhookCapabilities)
		apiRouter.GET("/webhooks/manual.pdf", middleware.UserAuth(), middleware.DisableCache(), middleware.CriticalRateLimit(), controller.DownloadWebhookManual)
		systemWebhookRoute.Use(middleware.RootAuth(), middleware.DisableCache())
		systemWebhookRoute.GET("", controller.GetSystemWebhookSettings)
		systemWebhookRoute.PUT("", middleware.CriticalRateLimit(), controller.SaveSystemWebhookSettings)
		systemWebhookRoute.POST("/:topic/test", middleware.CriticalRateLimit(), controller.TestSystemWebhook)
		for _, path := range []string{"/webhook-endpoints", "/asset-library/webhook-endpoints"} {
			webhookRoute := apiRouter.Group(path)
			webhookRoute.Use(middleware.UserAuth(), middleware.DisableCache())
			webhookRoute.GET("", controller.ListAssetWebhookEndpoints)
			webhookRoute.POST("", middleware.CriticalRateLimit(), controller.CreateAssetWebhookEndpoint)
			webhookRoute.PUT("/:id", middleware.CriticalRateLimit(), controller.UpdateWebhookEndpoint)
			webhookRoute.DELETE("/:id", middleware.CriticalRateLimit(), controller.DeleteAssetWebhookEndpoint)
			webhookRoute.POST("/:id/test", middleware.CriticalRateLimit(), controller.TestAssetWebhookEndpoint)
		}
		assetCopyRoute := apiRouter.Group("/asset-library/admin")
		assetCopyRoute.Use(middleware.AdminAuth(), middleware.DisableCache())
		{
			assetCopyRoute.POST("/copies", middleware.UserCriticalRateLimit("asset-copy"), controller.CopyAssetGroups)
			assetCopyRoute.GET("/copies/:id", controller.GetAssetCopy)
			assetCopyRoute.POST("/copies/:id/delete-sources", middleware.UserCriticalRateLimit("asset-copy"), controller.DeleteAssetCopySources)
			assetCopyRoute.POST("/users/:id/purge", middleware.UserCriticalRateLimit("asset-purge"), controller.PurgeUserAssets)
			assetCopyRoute.GET("/owners", controller.ListAssetOwners)
		}
		assetLibraryAdminRoute := apiRouter.Group("/asset-library/admin")
		assetLibraryAdminRoute.Use(middleware.RootAuth(), middleware.DisableCache())
		{
			assetLibraryAdminRoute.GET("/libraries", controller.ListAssetLibraryConnections)
			assetLibraryAdminRoute.POST("/libraries", controller.SaveAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/merge", controller.MergeAssetLibraries)
			assetLibraryAdminRoute.PUT("/libraries/:library_id", controller.SaveAssetLibraryConnection)
			assetLibraryAdminRoute.DELETE("/libraries/:library_id", middleware.CriticalRateLimit(), controller.DeleteAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/test", controller.TestAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/:library_id/test", controller.TestAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/:library_id/sync", controller.SyncAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/:library_id/rebuild", middleware.CriticalRateLimit(), controller.RebuildAssetLibraryConnection)
			assetLibraryAdminRoute.POST("/libraries/:library_id/clear-failed", middleware.CriticalRateLimit(), controller.ClearAssetLibraryFailures)
			assetLibraryAdminRoute.GET("/channels", controller.ListAssetChannelConfigs)
			assetLibraryAdminRoute.PUT("/channels/:channel_id", controller.UpdateAssetChannelConfig)
			assetLibraryAdminRoute.POST("/channels/:channel_id/test", controller.TestAssetChannelConfig)
			assetLibraryAdminRoute.POST("/channels/:channel_id/sync", controller.SyncAssetChannel)
			assetLibraryAdminRoute.GET("/request-logs", controller.ListAssetRequestLogs)
			assetLibraryAdminRoute.GET("/request-logs/:id", controller.GetAssetRequestLogDetail)
			assetLibraryAdminRoute.GET("/sync-jobs", controller.ListAssetSyncJobs)
			assetLibraryAdminRoute.POST("/sync-jobs/:id/retry", controller.RetryAssetSyncJob)
		}
		performanceRoute := apiRouter.Group("/performance")
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		registerChannelRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		supplierTestRoute := apiRouter.Group("/supplier-test")
		supplierTestRoute.Use(middleware.AdminAuth(), middleware.DisableCache())
		{
			supplierTestRoute.POST("/models", controller.ListSupplierTestModels)
			supplierTestRoute.POST("/runs", controller.RunSupplierTest)
			supplierTestRoute.POST("/video/query", controller.QuerySupplierTestVideoTask)
		}
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/auto-groups", controller.GetTokenAutoGroups)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		logRoute.GET("/export", middleware.AdminAuth(), controller.ExportAllLogs)
		logRoute.GET("/self/export", middleware.UserAuth(), controller.ExportUserLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)
		logRoute.GET("/request-body", middleware.AdminAuth(), controller.GetLogRequestBody)
		logRoute.GET("/request-snapshots", middleware.AdminAuth(), controller.GetLogRequestSnapshots)
		logRoute.GET("/request-snapshots/:kind", middleware.AdminAuth(), controller.DownloadRequestSnapshot)

		systemTaskRoute := apiRouter.Group("/system-task")
		systemTaskRoute.Use(middleware.RootAuth())
		{
			systemTaskRoute.POST("/log-cleanup", controller.CreateLogCleanupSystemTask)
			systemTaskRoute.POST("/request-body-archive", controller.CreateRequestBodyArchiveSystemTask)
			systemTaskRoute.GET("/list", controller.ListSystemTasks)
			systemTaskRoute.GET("/current", controller.GetCurrentSystemTask)
			systemTaskRoute.GET("/:task_id", controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info")
		systemInfoRoute.Use(middleware.RootAuth())
		{
			systemInfoRoute.GET("/monitor", controller.GetRuntimeMonitor)
			systemInfoRoute.GET("/instances", controller.ListSystemInstances)
			systemInfoRoute.DELETE("/stale-instances", controller.DeleteStaleSystemInstances)
			systemInfoRoute.DELETE("/instances/:node_name", controller.DeleteStaleSystemInstance)
		}

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/", middleware.AdminAuth(), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/flow", middleware.AdminAuth(), controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		{
			groupRoute.GET("/", controller.GetGroups)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("/", middleware.AdminAuth(), controller.GetAllTask)
			taskRoute.GET("/:task_id/request-body", middleware.AdminAuth(), controller.GetTaskRequestBody)
			taskRoute.GET("/:task_id/request-snapshots", middleware.AdminAuth(), controller.GetTaskRequestSnapshots)
			taskRoute.GET("/:task_id/request-snapshots/:kind", middleware.AdminAuth(), controller.DownloadRequestSnapshot)
			taskRoute.GET("/:task_id/poll-history", middleware.AdminAuth(), controller.GetTaskPollHistory)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.GET("/", controller.GetAllVendors)
			vendorRoute.GET("/search", controller.SearchVendors)
			vendorRoute.GET("/:id", controller.GetVendorMeta)
			vendorRoute.POST("/", controller.CreateVendorMeta)
			vendorRoute.PUT("/", controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", controller.SyncUpstreamModels)
			modelsRoute.GET("/missing", controller.GetMissingModels)
			modelsRoute.GET("/", controller.GetAllModelsMeta)
			modelsRoute.GET("/search", controller.SearchModelsMeta)
			modelsRoute.GET("/:id", controller.GetModelMeta)
			modelsRoute.POST("/", controller.CreateModelMeta)
			modelsRoute.PUT("/", controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}
