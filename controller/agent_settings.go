package controller

import (
	"net/netip"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// The Web session identifies the owner. Neither endpoint accepts a token ID or key.
type agentSettingsInput struct {
	Status          int      `json:"status" binding:"required"`
	ExpiredTime     int64    `json:"expired_time" binding:"required"`
	UnlimitedQuota  *bool    `json:"unlimited_quota" binding:"required"`
	RemainQuota     *int     `json:"remain_quota"`
	Group           *string  `json:"group" binding:"required"`
	AutoGroups      []string `json:"auto_groups" binding:"required"`
	CrossGroupRetry *bool    `json:"cross_group_retry" binding:"required"`
	ModelLimits     *string  `json:"model_limits" binding:"required"`
	AllowIPs        *string  `json:"allow_ips" binding:"required"`
}

func agentSettingsView(token *model.Token) (gin.H, error) {
	groups, err := token.GetAutoGroups()
	if err != nil {
		return nil, err
	}
	if groups == nil {
		groups = []string{}
	}
	return gin.H{
		"name": token.Name, "status": token.Status, "expired_time": token.ExpiredTime,
		"remain_quota": token.RemainQuota, "unlimited_quota": token.UnlimitedQuota,
		"group": token.Group, "auto_groups": groups, "cross_group_retry": token.CrossGroupRetry,
		"model_limits": token.ModelLimits, "model_limits_enabled": token.ModelLimitsEnabled, "allow_ips": token.AllowIps,
	}, nil
}

func sendAgentSettings(c *gin.Context, token *model.Token) {
	view, err := agentSettingsView(token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func EnsureAgentSettings(c *gin.Context) {
	token, err := model.GetOrCreateAgentToken(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	sendAgentSettings(c, token)
}

func UpdateAgentSettings(c *gin.Context) {
	var input agentSettingsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	token, err := model.GetAgentToken(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if input.Status != common.TokenStatusEnabled && input.Status != common.TokenStatusDisabled && input.Status != token.Status {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if input.ExpiredTime < -1 || (token.UnlimitedQuota && !*input.UnlimitedQuota && input.RemainQuota == nil) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if input.RemainQuota != nil {
		if *input.UnlimitedQuota {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		token.RemainQuota = *input.RemainQuota
		token.UnlimitedQuota = false
		if !validTokenQuota(c, token) {
			return
		}
	}
	token.UnlimitedQuota = *input.UnlimitedQuota
	token.ExpiredTime = input.ExpiredTime
	token.Status = input.Status
	if token.Status == common.TokenStatusEnabled {
		if token.ExpiredTime != -1 && token.ExpiredTime <= common.GetTimestamp() {
			common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
			return
		}
		if !token.UnlimitedQuota && token.RemainQuota <= 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
			return
		}
	}
	token.Group = *input.Group
	if token.Group != "" {
		userGroup, err := getTokenRequestUserGroup(c)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if (token.Group == "auto" && !service.GroupInUserUsableGroups(userGroup, token.Group)) || (token.Group != "auto" && !service.IsUserSelectableGroup(userGroup, token.Group)) {
			common.ApiErrorI18n(c, i18n.MsgTokenAutoGroupsInvalid, map[string]any{"Group": token.Group})
			return
		}
	}
	token.CrossGroupRetry = token.Group == "auto" && *input.CrossGroupRetry
	if token.Group != "auto" {
		input.AutoGroups = nil
	}
	if !setTokenAutoGroups(c, token, input.AutoGroups) {
		return
	}
	token.AllowIps = input.AllowIPs
	for _, ip := range token.GetIpLimits() {
		if _, err := netip.ParseAddr(ip); err != nil {
			if _, err := netip.ParsePrefix(ip); err != nil {
				common.ApiErrorI18n(c, i18n.MsgInvalidParams)
				return
			}
		}
	}
	token.ModelLimits = strings.TrimSpace(*input.ModelLimits)
	token.ModelLimitsEnabled = token.ModelLimits != ""
	if err := token.UpdateAgentSettings(input.RemainQuota != nil); err != nil {
		common.ApiError(c, err)
		return
	}
	sendAgentSettings(c, token)
}
