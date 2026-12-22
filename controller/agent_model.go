package controller

import (
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type AgentModel struct {
	ModelID             string `json:"modelId"`
	ModelName           string `json:"modelName"`
	Provider            string `json:"provider"`
	APIFormat           string `json:"apiFormat"`
	Description         string `json:"description,omitempty"`
	SupportsToolCalling bool   `json:"supportsToolCalling,omitempty"`
	AgenticReady        bool   `json:"agenticReady,omitempty"`
	SupportsImage       bool   `json:"supportsImage,omitempty"`
	SupportsThinking    bool   `json:"supportsThinking,omitempty"`
	SupportsVideo       bool   `json:"supportsVideo,omitempty"`
	ContextWindow       int    `json:"contextWindow,omitempty"`
	MaxTokens           int    `json:"maxTokens,omitempty"`
	RuntimeProfile      string `json:"runtimeProfile,omitempty"`
}

func agentSuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "data": data})
}

func agentFailure(c *gin.Context, status, code int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": code, "message": message})
}

func AgentAvailableModels(c *gin.Context) {
	token, err := model.GetAgentToken(c.GetInt("id"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		agentSuccess(c, []AgentModel{})
		return
	}
	if err != nil {
		agentFailure(c, http.StatusInternalServerError, 50000, "读取桌面专属令牌失败")
		return
	}
	models, err := agentModels(c, token, "")
	if err != nil {
		agentFailure(c, http.StatusInternalServerError, 50000, "读取可用模型失败")
		return
	}
	agentSuccess(c, models)
}

// AgentModelAllowed is shared with E. Pass the freshly loaded dedicated token
// and the requested wire protocol, never a client-supplied token or cached list.
func AgentModelAllowed(c *gin.Context, token *model.Token, modelID, apiFormat string) (bool, error) {
	if modelID == "" {
		return false, nil
	}
	models, err := agentModels(c, token, modelID)
	if err != nil || len(models) == 0 {
		return false, err
	}
	return models[0].APIFormat == apiFormat, nil
}

func agentModels(c *gin.Context, token *model.Token, requested string) ([]AgentModel, error) {
	out := []AgentModel{}
	id := c.GetInt("id")
	if id <= 0 || token == nil || token.UserId != id || token.SystemType == nil || *token.SystemType != model.AgentSystemType ||
		token.DeletedAt.Valid || token.Status != common.TokenStatusEnabled ||
		(token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp()) || (!token.UnlimitedQuota && token.RemainQuota <= 0) {
		return out, nil
	}
	if ips := token.GetIpLimits(); len(ips) != 0 {
		ip := net.ParseIP(c.ClientIP())
		if ip == nil || !common.IsIpInCIDRList(ip, ips) {
			return out, nil
		}
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		return nil, err
	}
	if user.Status != common.UserStatusEnabled {
		return out, nil
	}
	// Scope the list independently from E's relay context. No raw key is needed.
	scope := c.Copy()
	common.SetContextKey(scope, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(scope, constant.ContextKeyTokenGroup, token.Group)
	switch token.Group {
	case "":
	case "auto":
		if !service.GroupInUserUsableGroups(user.Group, "auto") {
			return out, nil
		}
		auto, err := token.GetAutoGroups()
		if err != nil {
			return nil, err
		}
		if len(auto) > 0 {
			common.SetContextKey(scope, constant.ContextKeyTokenAutoGroups, auto)
		}
	default:
		if !service.IsUserSelectableGroup(user.Group, token.Group) {
			return out, nil
		}
	}
	common.SetContextKey(scope, constant.ContextKeyTokenModelLimitEnabled, token.ModelLimitsEnabled)
	if token.ModelLimitsEnabled {
		common.SetContextKey(scope, constant.ContextKeyTokenModelLimit, token.GetModelLimitsMap())
	}
	names, groups, err := availableModelNames(scope)
	if err != nil || len(names) == 0 {
		return out, err
	}
	if requested != "" {
		if !slices.Contains(names, requested) {
			return out, nil
		}
		names = []string{requested}
	}
	routes, err := model.GetAgentModelRoutes(names, groups)
	if err != nil {
		return nil, err
	}
	pricing := model.GetPricing()
	vendors := agentVendors()
	for _, p := range pricing {
		route, allowed := routes[p.ModelName]
		if !allowed || agentModelKind(p) != "text" {
			continue
		}
		provider := vendors[p.VendorID]
		if provider == "" {
			provider = channelOwnerName(route.ChannelType)
		}
		p.SupportedEndpointTypes = route.Endpoints
		m, ok := agentChatModel(c, p, provider)
		if ok {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b AgentModel) int { return strings.Compare(a.ModelID, b.ModelID) })
	return out, nil
}

func agentVendors() map[int]string {
	result := make(map[int]string)
	for _, vendor := range model.GetVendors() {
		result[vendor.ID] = strings.TrimSpace(vendor.Name)
	}
	return result
}

func agentModelKind(p model.Pricing) string {
	switch {
	case p.VideoPricing != nil || slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeOpenAIVideo):
		return "video"
	case slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeImageGeneration):
		return "image"
	case slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeEmbeddings),
		slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeJinaRerank):
		return ""
	}
	name := strings.ToLower(p.ModelName)
	if strings.Contains(name, "embedding") || strings.Contains(name, "rerank") ||
		strings.HasPrefix(name, "whisper-") || strings.HasPrefix(name, "tts-") {
		return ""
	}
	if slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeOpenAI) ||
		slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeAnthropic) {
		return "text"
	}
	return ""
}

func agentChatModel(c *gin.Context, p model.Pricing, provider string) (AgentModel, bool) {
	m := AgentModel{ModelID: p.ModelName, ModelName: p.ModelName, Provider: provider, Description: p.Description}
	if p.ModelName == "yd-fast" || p.ModelName == "yd-ultra" {
		return m, false
	}
	for _, endpoint := range p.SupportedEndpointTypes {
		if endpoint == constant.EndpointTypeOpenAI || endpoint == constant.EndpointTypeAnthropic {
			m.APIFormat = string(endpoint)
			break
		}
	}
	// Only use explicit metadata. An OpenAI-compatible endpoint alone says
	// nothing about tool support or context size.
	for _, tag := range strings.Split(p.Tags, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(tag), "=")
		switch strings.ToLower(key) {
		case "tools", "tool-calling", "supportstoolcalling", "工具调用":
			m.SupportsToolCalling = value == "" || value == "true"
		case "agenticready", "agentic-ready":
			m.AgenticReady = value == "" || value == "true"
		case "vision", "supportsimage", "视觉":
			m.SupportsImage = value == "" || value == "true"
		case "thinking", "reasoning", "supportsthinking", "推理":
			m.SupportsThinking = value == "" || value == "true"
		case "contextwindow", "maxtokens":
			if n, err := strconv.Atoi(value); err == nil && n > 0 {
				if strings.EqualFold(key, "contextWindow") {
					m.ContextWindow = n
				} else {
					m.MaxTokens = n
				}
			}
		}
	}
	m.AgenticReady = m.AgenticReady && m.SupportsToolCalling
	// NovaPath modelRuntimeProfiles.ts requires this opt-in for K3.
	if strings.EqualFold(p.ModelName, "kimi-k3") || strings.EqualFold(p.ModelName, "kimi-k3-youdaoinner") {
		caps := strings.Split(c.GetHeader("X-LobsterAI-Client-Capabilities"), ",")
		if strings.TrimSpace(c.GetHeader("X-LobsterAI-Client-Version")) == "" ||
			!slices.ContainsFunc(caps, func(s string) bool { return strings.TrimSpace(s) == "kimi-k3-agentic-v1" }) ||
			!m.AgenticReady || !slices.Contains(p.SupportedEndpointTypes, constant.EndpointTypeOpenAI) {
			return m, false
		}
		m.APIFormat = "openai"
		m.RuntimeProfile = "moonshot-kimi-k3"
		m.SupportsImage, m.SupportsVideo, m.SupportsThinking = true, true, true
		m.ContextWindow, m.MaxTokens = 1_048_576, 1_048_576
	}
	return m, m.APIFormat != ""
}

func AgentResolvePreset(c *gin.Context) {
	var req struct {
		SessionID     string `json:"sessionId"`
		RequiresImage *bool  `json:"requiresImage"`
	}
	id := c.Param("modelId")
	if (id != "yd-fast" && id != "yd-ultra") || c.ShouldBindJSON(&req) != nil || strings.TrimSpace(req.SessionID) == "" || req.RequiresImage == nil {
		agentFailure(c, http.StatusBadRequest, 40000, "模型预设参数无效")
		return
	}
	agentFailure(c, http.StatusOK, 40001, "当前未启用模型预设")
}
