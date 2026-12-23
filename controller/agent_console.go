package controller

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func AgentOverview(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	preference := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
	plans := []gin.H{}
	if preference != "wallet_only" {
		active, err := model.GetAllActiveUserSubscriptions(id)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		for _, entry := range active {
			sub := entry.Subscription
			plan, err := model.GetSubscriptionPlanById(sub.PlanId)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			plans = append(plans, gin.H{"id": sub.Id, "title": plan.Title, "remaining": max(int64(0), sub.AmountTotal-sub.AmountUsed), "unlimited": sub.AmountTotal == 0, "expires": sub.EndTime})
		}
	}
	result := gin.H{"wallet": user.Quota, "preference": preference, "plans": plans, "initialized": false, "has_usage": false, "settings": nil, "models": []string{}, "model_count": 0}
	token, err := model.GetAgentToken(id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiSuccess(c, result)
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	settings, err := agentSettingsView(token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.Set(model.RequestedOutputType, "all")
	available, err := agentModels(c, token, "")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	names := []string{}
	seen := map[string]bool{}
	for _, m := range available {
		if !seen[m.ModelID] {
			names = append(names, m.ModelID)
			seen[m.ModelID] = true
		}
	}
	history, err := model.HasAgentUsage(c.Request.Context(), id, token.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result["initialized"], result["has_usage"], result["settings"], result["models"], result["model_count"] = true, history, settings, names, len(names)
	common.ApiSuccess(c, result)
}

func AgentUsage(c *gin.Context) {
	view, err := service.BuildAgentPeriod(c.Request.Context(), c.GetInt("id"), c.DefaultQuery("range", "7d"), time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func agentLogView(c *gin.Context, statsOnly bool) {
	filter := costAccountingFilterFromQuery(c)
	filter.UserID = c.GetInt("id")
	page := common.GetPageQuery(c)
	limit := page.GetPageSize()
	if statsOnly {
		limit = 0
	}
	items, stats, err := model.AgentChargePage(c.Request.Context(), filter, page.GetStartIdx(), limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if statsOnly {
		common.ApiSuccess(c, gin.H{"quota": stats.Quota, "records": stats.Records, "requests": stats.Requests})
		return
	}
	page.SetTotal(int(stats.Records))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}
