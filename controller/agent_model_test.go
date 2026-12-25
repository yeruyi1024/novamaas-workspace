package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/schedule"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentAvailableModelsAndRelayAccess(t *testing.T) {
	withSelfUseModeEnabled(t)
	oldGroups, oldRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		model.InvalidatePricingCache()
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","auto":"Auto","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.GroupChannelRatio{}))
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "alice", Group: "default", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, Name: "openai", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 2, Type: constant.ChannelTypeAnthropic, Name: "other", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "chat-a", ChannelId: 2, Enabled: true},
		{Group: "default", Model: "chat-a", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "chat-b", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "gpt-image-1", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "vip-only", ChannelId: 1, Enabled: true},
	}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: 42, Name: "novapath", Key: "ordinary", UnlimitedQuota: true}).Error)
	model.InvalidatePricingCache()
	request := func() []AgentModel {
		r := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(r)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/models/available?userId=88", nil)
		c.Set("id", 42)
		AgentAvailableModels(c)
		require.Equal(t, 200, r.Code, r.Body.String())
		var resp struct {
			Code int          `json:"code"`
			Data []AgentModel `json:"data"`
		}
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &resp))
		require.Zero(t, resp.Code)
		require.NotNil(t, resp.Data)
		return resp.Data
	}
	assert.Empty(t, request())
	token, err := model.GetOrCreateAgentToken(42)
	require.NoError(t, err)
	require.NoError(t, db.Model(token).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "chat-a,vip-only,gpt-image-1"}).Error)
	items := request()
	require.Len(t, items, 1)
	assert.Equal(t, "chat-a", items[0].ModelID)
	assert.Equal(t, "openai", items[0].APIFormat)
	assert.NotEmpty(t, items[0].Provider)
	// The same ID has a different preferred transport in the other group.
	require.NoError(t, db.Model(token).Update("group", "vip").Error)
	vip := request()
	require.Len(t, vip, 2)
	assert.Equal(t, "chat-a", vip[0].ModelID)
	assert.Equal(t, "anthropic", vip[0].APIFormat)
	require.NoError(t, db.Model(token).Update("group", "").Error)
	assert.False(t, items[0].SupportsToolCalling)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/api/proxy/v1/chat/completions", nil)
	c.Set("id", 42)
	allowed, err := AgentModelAllowed(c, token, "chat-a", "openai")
	require.NoError(t, err)
	assert.True(t, allowed)
	// Discovery hides closed channels. A retry still needs the authorized
	// list, but cannot use an ID until the channel opens.
	closed := &schedule.Weekly{Enabled: true, Timezone: "UTC", Rules: []schedule.Rule{{
		Weekdays: []time.Weekday{(time.Now().UTC().Weekday() + 2) % 7}, Start: "00:00", End: "24:00",
	}}}
	require.NoError(t, db.Model(&model.Channel{Id: 1}).Updates(&model.Channel{Availability: closed}).Error)
	assert.Empty(t, request())
	ch, err := model.GetAgentChannel([]int{1}, "default", "chat-a", 0, "/v1/chat/completions")
	require.NoError(t, err)
	assert.Nil(t, ch)
	require.NoError(t, db.Model(&model.Channel{Id: 1}).Update("availability", nil).Error)
	ordinary := *token
	ordinary.SystemType = nil
	allowed, err = AgentModelAllowed(c, &ordinary, "chat-a", "openai")
	require.NoError(t, err)
	assert.False(t, allowed)
	require.NoError(t, db.Model(token).Update("model_limits", "chat-b").Error)
	items = request()
	require.Len(t, items, 1)
	assert.Equal(t, "chat-b", items[0].ModelID)
	updated, err := model.GetAgentToken(42)
	require.NoError(t, err)
	allowed, err = AgentModelAllowed(c, updated, "chat-a", "openai")
	require.NoError(t, err)
	assert.False(t, allowed)
	require.NoError(t, db.Model(token).Updates(map[string]any{"group": "auto", "auto_groups": `["vip"]`, "model_limits": "vip-only,chat-b"}).Error)
	items = request()
	require.Len(t, items, 1)
	assert.Equal(t, "vip-only", items[0].ModelID)
	require.NoError(t, db.Model(token).Update("group", "forbidden").Error)
	assert.Empty(t, request())
	require.NoError(t, db.Model(token).Updates(map[string]any{"group": "", "unlimited_quota": false, "remain_quota": 0}).Error)
	assert.Empty(t, request())
}

func TestAgentClientCapabilities(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/models/available", nil)
	p := model.Pricing{ModelName: "kimi-k3", Tags: "tools,agenticReady", SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI}}
	_, ok := agentChatModel(c, p, "moonshot")
	assert.False(t, ok)
	c.Request.Header.Set("X-LobsterAI-Client-Capabilities", "virtual-models-v1, kimi-k3-agentic-v1")
	c.Request.Header.Set("X-LobsterAI-Client-Version", "2026.12.17")
	m, ok := agentChatModel(c, p, "moonshot")
	require.True(t, ok)
	assert.True(t, m.AgenticReady)
	assert.Equal(t, "moonshot-kimi-k3", m.RuntimeProfile)
	p.Tags = ""
	_, ok = agentChatModel(c, p, "moonshot")
	assert.False(t, ok)
	p.ModelName = "claude"
	p.SupportedEndpointTypes = []constant.EndpointType{constant.EndpointTypeAnthropic}
	m, ok = agentChatModel(c, p, "anthropic")
	require.True(t, ok)
	assert.Equal(t, "anthropic", m.APIFormat)
}

func TestAgentPublicPricing(t *testing.T) {
	items := []model.Pricing{
		{ModelName: "chat", EnableGroup: []string{"default"}, SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI}},
		{ModelName: "hidden", EnableGroup: []string{"private"}, SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAI}},
		{ModelName: "image", QuotaType: 1, ModelPrice: 0.5, EnableGroup: []string{"all"}, SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeImageGeneration}},
		{ModelName: "video", EnableGroup: []string{"default"}, SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo}},
	}
	got := buildAgentPrices(filterPricingByUsableGroups(items, map[string]string{"default": "Default"}), nil, nil)
	require.Len(t, got.Text, 1)
	assert.Equal(t, "chat", got.Text[0].ModelID)
	require.Len(t, got.Image, 1)
	require.NotNil(t, got.Image[0].UnitPriceYuan)
	assert.Equal(t, 0.5*operation_setting.USDExchangeRate, *got.Image[0].UnitPriceYuan)
	variable := buildAgentPrices(items, nil, map[string]bool{"image": true})
	require.Len(t, variable.Image, 1)
	assert.Nil(t, variable.Image[0].UnitPriceYuan)
	assert.Equal(t, "call", variable.Image[0].BillingUnit)
	require.Len(t, got.Video, 1)
	assert.Nil(t, got.Video[0].UnitPriceYuan)
	raw, err := common.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private")
	assert.NotContains(t, string(raw), "enable_groups")
}
