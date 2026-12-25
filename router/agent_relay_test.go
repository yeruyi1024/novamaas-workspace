package router

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentRelay(t *testing.T) {
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.AgentRequest{}, &model.AgentSession{}, &model.UserSession{}, &model.Channel{}, &model.Model{}, &model.Vendor{}, &model.Log{}, &model.UserSubscription{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	oldLog := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = oldLog })
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	old := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = old; model.InvalidatePricingCache() })
	user := model.User{Username: "agent-relay", Group: "default", Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(&user).Error)
	session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "desktop")
	require.NoError(t, err)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Empty(t, r.Header.Get("X-Lobster-User-Message"))
		assert.Empty(t, r.URL.Query().Get("key"))
		if r.URL.Path == "/v1/messages" {
			assert.Equal(t, "true", r.URL.Query().Get("beta"))
		}
		w.Header().Set("Content-Type", "application/json")
		var input struct {
			Stream bool `json:"stream"`
		}
		assert.NoError(t, common.DecodeJson(r.Body, &input))
		if input.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			if r.URL.Path == "/v1/messages" {
				w.Write([]byte(`event: message_start
data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"claude-3-5-sonnet-20241022","content":[],"usage":{"input_tokens":100,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10}}

event: message_stop
data: {"type":"message_stop"}

`))
				return
			}
			w.Write([]byte("data: " + `{"id":"chatcmpl-test","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"hello"}}]}` + "\n\ndata: [DONE]\n\n"))
			return
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			assert.Equal(t, "Bearer upstream", r.Header.Get("Authorization"))
			w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110}}`))
		case "/v1/messages":
			assert.Equal(t, "upstream", r.Header.Get("X-Api-Key"))
			assert.Empty(t, r.Header.Get("Authorization"))
			w.Write([]byte(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-3-5-sonnet-20241022","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":10}}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	service.InitHttpClient()
	for i, name := range []string{"gpt-4o", "claude-3-5-sonnet-20241022"} {
		kind := []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic}[i]
		channel := model.Channel{Name: name, Models: name, Type: kind, Key: "upstream", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default"}
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Enabled: true, Model: name}).Error)
	}
	model.InvalidatePricingCache()
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	// Disconnect only after the terminal event has flushed. Cancellation
	// during Flush itself is a possible write error and must stay a failure.
	var disconnect context.CancelFunc
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:agent_close_after_done", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.Log); ok && disconnect != nil {
			disconnect()
		}
	}))
	maxTokens := "32"
	stream := "false"
	post := func(path, name, auth string, status int) string {
		req := httptest.NewRequest("POST", "/api/proxy/v1/"+path+"?key=ignored&beta=true", strings.NewReader(`{"model":"`+name+`","messages":[{"role":"user","content":"hi"}],"max_tokens":`+maxTokens+`,"stream":`+stream+`}`))
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Api-Key", "ignored")
		req.Header.Set("X-Lobster-User-Message", "private")
		req.Header.Set("traceparent", "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01")
		req.Header.Set("X-Lobster-Session-Id", "session-A")
		req.Header.Set("Cookie", "test=private")
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		if path == "chat/completions" && stream == "true" && status == 200 {
			disconnect = func() {
				if strings.Contains(rec.Body.String(), "data: [DONE]") {
					cancel()
				}
			}
			defer func() { disconnect = nil }()
		}
		engine.ServeHTTP(rec, req)
		if path == "chat/completions" && stream == "true" && status == 200 {
			require.ErrorIs(t, ctx.Err(), context.Canceled)
		}
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.NotEmpty(t, rec.Header().Get("X-Lobster-Trace-Id"))
		assert.Equal(t, rec.Header().Get(common.RequestIdKey), rec.Header().Get("X-Lobster-Trace-Id"))
		return rec.Body.String()
	}
	assert.Contains(t, post("messages", "gpt-4o", "sk-invalid", 401), "authentication_error")
	assert.Contains(t, post("chat/completions", "gpt-4o", session.AccessToken, 200), "hello")
	token, err := model.GetAgentToken(user.Id)
	require.NoError(t, err)
	assert.Positive(t, token.UsedQuota)
	assert.Contains(t, post("messages", "gpt-4o", session.AccessToken, 403), "permission_error")
	assert.Contains(t, post("messages", "claude-3-5-sonnet-20241022", session.AccessToken, 200), "hello")
	stream = "true"
	assert.Contains(t, post("chat/completions", "gpt-4o", session.AccessToken, 200), "data: [DONE]")
	assert.Contains(t, post("messages", "claude-3-5-sonnet-20241022", session.AccessToken, 200), "event: message_stop")
	var records []model.AgentRequest
	require.NoError(t, db.Find(&records).Error)
	require.Len(t, records, 4)
	for _, r := range records {
		assert.Equal(t, "success", r.Status)
		assert.Equal(t, "0123456789abcdef0123456789abcdef", r.TraceID)
		assert.Equal(t, "session-A", r.SessionID)
		assert.Equal(t, token.Id, r.TokenID)
	}
	usage, err := service.AgentTraceUsage(t.Context(), user.Id, records[0].TraceID, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, 4, usage.RequestCount)
	assert.Positive(t, usage.CreditsUsed)
	assert.GreaterOrEqual(t, usage.Input, int64(300))
	maxTokens = "999999999999"
	post("chat/completions", "gpt-4o", session.AccessToken, 400)
	usage, err = service.AgentTraceUsage(t.Context(), user.Id, records[0].TraceID, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, 5, usage.RequestCount)
	assert.Equal(t, 1, usage.FailedRequestCount)
	require.NoError(t, db.Model(token).Update("status", common.TokenStatusDisabled).Error)
	post("chat/completions", "gpt-4o", session.AccessToken, 403)
}
func TestAgentImageLifecycle(t *testing.T) {
	setupRelayRouterTestDB(t)
	// Reproduce a request received in a cheaper window, processed after it ends.
	received := time.Now().UTC().AddDate(0, 0, -2)
	original := config.GlobalConfig.ExportAllConfigs()
	oldFX, oldUnit := operation_setting.ModelExchangeRate(), common.QuotaPerUnit
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(original))
		require.NoError(t, ratio_setting.UpdateCNYPrices("{}"))
		operation_setting.SetModelExchangeRate(oldFX)
		common.QuotaPerUnit = oldUnit
	})
	operation_setting.SetModelExchangeRate(7)
	common.QuotaPerUnit = 500000
	require.NoError(t, ratio_setting.UpdateCNYPrices(`{"dall-e-3":{"per_request":0.28}}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		billing_setting.TimePricingOptionKey: fmt.Sprintf(`{"dall-e-3":{"enabled":true,"timezone":"UTC","rules":[{"weekdays":[%d],"start":"00:00","end":"24:00","multiplier":0.5}]}}`, received.Weekday()),
	}))
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.AgentSubmission{}, &model.AgentRequest{}, &model.AgentSession{}, &model.UserSession{}, &model.Channel{}, &model.Model{}, &model.Vendor{}, &model.Log{}, &model.UserSubscription{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	oldLog := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = oldLog })
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	old := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() { operation_setting.SelfUseModeEnabled = old; model.InvalidatePricingCache() })
	user := model.User{Username: "agent-relay", Group: "default", Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(&user).Error)
	session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "desktop")
	require.NoError(t, err)
	token, err := model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	require.NotNil(t, token)
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, "/v1/images/generations", r.URL.Path)
		assert.Equal(t, "Bearer upstream", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Idempotency-Key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB"}]}`))
	}))
	defer upstream.Close()
	service.InitHttpClient()
	for i, output := range []string{"image", "text"} {
		priority := int64(i + 1)
		channel := model.Channel{Name: output, Models: "dall-e-3", OutputType: output, Type: constant.ChannelTypeOpenAI, Key: "upstream", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default", Priority: &priority}
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Enabled: true, Model: "dall-e-3", Priority: &priority}).Error)
	}
	model.InvalidatePricingCache()
	engine := gin.New()
	engine.Use(middleware.RequestId(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyRequestReceivedTime, received)
	})
	SetRelayRouter(engine)
	call := func(method, path, prompt, key string, status int) string {
		req := httptest.NewRequest(method, "/api/agent/v1/"+path, strings.NewReader(`{"model":"dall-e-3","prompt":"`+prompt+`","n":1,"size":"1024x1024"}`))
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	all := call("GET", "models?type=all", "", "", 200)
	assert.Contains(t, all, `"outputType":"image"`)
	assert.Contains(t, all, `"outputType":"text"`)
	assert.NotContains(t, all, `"unitPriceYuan"`, "dynamic prices have no fixed unit price")
	assert.NotContains(t, call("GET", "models", "", "", 200), `"outputType":"image"`)
	path := "images/generations"
	call("POST", path, "a", "", 400)
	var reply struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.UnmarshalJsonStr(call("POST", path, "a", "first", 202), &reply))
	require.NotEmpty(t, reply.ID)
	assert.Contains(t, call("POST", path, "a", "first", 200), reply.ID)
	call("POST", path, "b", "first", 409)
	query := "images/tasks/" + reply.ID
	call("GET", "videos/"+reply.ID, "", "", 404)
	assert.Contains(t, call("POST", query+"/cancel", "", "", 409), "cancel_not_supported")
	require.Equal(t, 0, calls)
	// A12: the queue candidate loses priority before dispatch.
	queuedTask, err := model.AgentMediaTask(user.Id, reply.ID, "image")
	require.NoError(t, err)
	replacement := model.Channel{Name: "dispatch", Models: "dall-e-3", OutputType: "image", Type: constant.ChannelTypeOpenAI, Key: "upstream", BaseURL: &upstream.URL, Status: 1, Group: "default", Priority: common.GetPointer(int64(3))}
	require.NoError(t, replacement.Insert())
	require.NotEqual(t, queuedTask.ChannelId, replacement.Id)
	require.NoError(t, db.Create(&model.GroupChannelRatio{GroupName: "default", ChannelID: replacement.Id, Ratio: common.GetPointer("0.8"), Version: 3}).Error)
	model.InvalidatePricingCache()
	controller.RunAgentImage(reply.ID)
	controller.RunAgentImage(reply.ID)
	assert.Contains(t, call("GET", query, "", "", 200), `"status":"completed"`)
	completed, err := model.AgentMediaTask(user.Id, reply.ID, "image")
	require.NoError(t, err)
	assert.Equal(t, 8000, completed.Quota, "¥0.28 / 7 × 500000 × 0.5 × 0.8")
	assert.Equal(t, replacement.Id, completed.ChannelId)
	require.NotNil(t, completed.PrivateData.BillingContext)
	assert.Equal(t, "channel", completed.PrivateData.BillingContext.SaleRatioSource)
	assert.Equal(t, int64(3), completed.PrivateData.BillingContext.SaleRuleVersion)
	assert.Equal(t, 0.4, completed.PrivateData.BillingContext.GroupRatio)
	assert.True(t, strings.HasPrefix(call("GET", query+"/content", "", "", 200), "\x89PNG"))
	require.Equal(t, 1, calls)
	assert.Contains(t, call("POST", path+"?sync=true", "b", "", 200), "b64_json")
	assert.Equal(t, 2, calls)
	queued := call("POST", path, "c", "disabled-before-start", 202)
	assert.Contains(t, queued, `"billing_status":"pending"`)
	require.NoError(t, common.UnmarshalJsonStr(queued, &reply))
	require.NoError(t, db.Model(token).Update("status", common.TokenStatusDisabled).Error)
	controller.RunAgentImage(reply.ID)
	assert.Contains(t, call("GET", "images/tasks/"+reply.ID, "", "", 200), `"status":"failed"`)
	assert.Equal(t, 2, calls)
}
