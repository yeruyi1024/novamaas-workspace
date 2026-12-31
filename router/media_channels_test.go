package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func submitMediaTask(t *testing.T, engine http.Handler, path, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixtureowner")
	req.Header.Set("Content-Type", "application/json")
	if path == constant.DashScopeVideoPath {
		req.Header.Set("X-DashScope-Async", "enable")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, want, w.Code, w.Body.String())
	return w
}

func setMediaTaskPrice(t *testing.T, name string, price b.MediaPricing) {
	t.Helper()
	fx := operation_setting.ModelExchangeRate()
	t.Cleanup(func() {
		b.PublishMediaPricing(nil)
		operation_setting.SetModelExchangeRate(fx)
	})
	operation_setting.SetModelExchangeRate(7)
	b.PublishMediaPricing(map[string]b.MediaPricing{name: price})
}

func TestQwenMediaOrder(t *testing.T) {
	setupSalePricing(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Model{}, &model.Vendor{}, &model.UserSubscription{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	oldFX, oldEnabled, oldBatch := operation_setting.ModelExchangeRate(), common.LogConsumeEnabled, common.BatchUpdateEnabled
	oldPass := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	service.InitHttpClient()
	transport := service.GetHttpClient().Transport
	t.Cleanup(func() {
		service.GetHttpClient().Transport = transport
		common.LogConsumeEnabled, common.BatchUpdateEnabled = oldEnabled, oldBatch
		model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPass
		operation_setting.SetModelExchangeRate(oldFX)
		b.PublishMediaPricing(nil)
		model.InvalidatePricingCache()
	})
	common.LogConsumeEnabled, common.BatchUpdateEnabled = true, false
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	operation_setting.SetModelExchangeRate(7)
	common.QuotaPerUnit = 500000
	pricing, err := b.ParseMediaPricing(`{"photo":{"mode":"image","currency":"CNY","input":"0.05","rates":[{"resolution":"1K","price":"0.08"},{"resolution":"2K","price":"0.16"}]}}`)
	require.NoError(t, err)
	b.PublishMediaPricing(pricing)
	user := model.User{Username: "qwen-user", Group: "default", Status: common.UserStatusEnabled, Quota: 50000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "qwenordinary", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 50000}
	require.NoError(t, db.Create(&token).Error)
	channel := model.Channel{Name: "Qwen", Models: "photo", ModelMapping: common.GetPointer(`{"photo":"qwen-image-3.5"}`), Type: constant.ChannelTypeAli, Key: "provider", Group: "default", Status: common.ChannelStatusEnabled, OutputType: "image", CostDiscount: "0.60"}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Enabled: true, Model: "photo"}).Error)
	model.InvalidatePricingCache()
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	calls := 0
	service.GetHttpClient().Transport = hyTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		assert.Equal(t, "qwen-image-3.5", gjson.GetBytes(data, "model").String())
		assert.Equal(t, "https://example.org/last.png", gjson.GetBytes(data, "input.messages.0.content.0.image").String())
		assert.Equal(t, "false", gjson.GetBytes(data, "parameters.enable_thinking").Raw)
		assert.Equal(t, "0", gjson.GetBytes(data, "parameters.seed").Raw)
		var reserved model.Token
		require.NoError(t, db.First(&reserved, token.Id).Error)
		assert.Equal(t, 50000-41429, reserved.RemainQuota)
		operation_setting.SetModelExchangeRate(9)
		raw := `{"output":{"choices":[{"finish_reason":"stop","message":{"content":[{"image":"https://example.org/out.png"}]}}]},"usage":{"input_image_count":2,"output_image_count":1,"input_image_type":"qima_input_2k","output_image_type":"qima_output_2k","output_width":2048,"output_height":2048}}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	const body = `{"model":"photo","prompt":"paint","size":"2048x2048","image":["https://example.org/last.png","https://example.org/ref.png"],"n":3,"seed":0,"enable_thinking":false}`
	call := func(raw string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token.Key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	w := call(strings.Replace(body, `"n":3`, `"parameters":{"n":7}`, 1))
	require.Equal(t, 400, w.Code, w.Body.String())
	w = call(body)
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "out.png")
	assert.NotContains(t, w.Body.String(), "qima")
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 50000-18571, user.Quota)
	assert.Equal(t, user.Quota, token.RemainQuota)
	var log model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).First(&log).Error)
	assert.Equal(t, 18571, log.Quota)
	assert.Equal(t, "photo", log.ModelName)
	assert.NotContains(t, log.Other, "example.org")
	operation_setting.SetModelExchangeRate(7)
	w = call(body)
	assert.GreaterOrEqual(t, w.Code, 400)
	assert.Equal(t, 1, calls)
}

func TestDashScopeMediaSettlement(t *testing.T) {
	for _, tc := range []struct {
		model, params, usage string
		target               int
		served               string
	}{
		{"happywan", `"resolution":"720P","duration":10`, `"duration":15,"input_video_duration":5,"output_video_duration":10,"SR":720,"dynamic_range":"sdr"`, 428571, ""},
		{"happywan-prime", `"resolution":"4K","duration":10,"dynamic_range":"hdr"`, `"duration":15,"input_video_duration":5,"output_video_duration":10,"SR":2160,"dynamic_range":"hdr"`, 785714, ""},
		{"wan3.0-video-prime", `"resolution":"720P","duration":10`, `"duration":15,"input_video_duration":5,"output_video_duration":10,"SR":720,"served_model":"wan3.0-video"`, 428571, "wan3.0-video"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					_, _ = io.WriteString(w, `{"output":{"task_id":"media-id","task_status":"PENDING"}}`)
					return
				}
				_, _ = io.WriteString(w, `{"output":{"task_id":"media-id","task_status":"SUCCEEDED","video_url":"https://example.org/movie.mp4"},"usage":{`+tc.usage+`}}`)
			}))
			defer server.Close()
			engine := dashScopeTestRouter(t, server.URL)
			p := b.MediaPricing{Currency: "CNY", Mode: b.MediaIO, Rates: []b.MediaRate{{Resolution: "720P", Input: common.GetPointer("0.20"), Price: "0.50"}, {Resolution: "4K", HDR: common.GetPointer(true), Input: common.GetPointer("0.20"), Price: "1"}}}
			setMediaTaskPrice(t, tc.model, p)
			if tc.model != "happywan" {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("type = ?", constant.ChannelTypeBGWHCM).Update("type", constant.ChannelTypeAli).Error)
			}
			body := `{"model":"` + tc.model + `","input":{"prompt":"boat","media":[{"type":"reference_video","url":"oss://example/ref.mp4"}]},"parameters":{` + tc.params + `}}`
			submitMediaTask(t, engine, constant.DashScopeVideoPath, body, http.StatusOK)
			b.PublishMediaPricing(nil)
			operation_setting.SetModelExchangeRate(9)
			service.RunTaskPollingOnce(t.Context(), nil)
			var task model.Task
			require.NoError(t, model.DB.First(&task).Error)
			require.NotNil(t, task.PrivateData.BillingContext.MediaBilling)
			s := task.PrivateData.BillingContext.MediaBilling
			require.Equal(t, "settled", s.Status)
			assert.Equal(t, tc.target, task.Quota)
			require.NotNil(t, s.Actual)
			assert.Equal(t, tc.served, s.Actual.ServedModel)
		})
	}
}

func TestDashScopeKlingBilledSeconds(t *testing.T) {
	const name = "kling/kling-v4-omni-reference-video-generation"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, "4k", gjson.GetBytes(raw, "parameters.mode").String())
			assert.Equal(t, "feature", gjson.GetBytes(raw, "input.media.0.type").String())
			_, _ = io.WriteString(w, `{"output":{"task_id":"kling-id","task_status":"PENDING"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"output":{"task_id":"kling-id","task_status":"SUCCEEDED","video_url":"https://example.org/clip.mp4"},"usage":{"SR":"4k","audio":true,"duration":20,"input_video_duration":5,"output_video_duration":10,"video_count":1}}`)
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	var ch model.Channel
	require.NoError(t, model.DB.Where("type = ?", constant.ChannelTypeAli).First(&ch).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: ch.Id, Model: name, Group: "default", Enabled: true, Weight: 10, Priority: common.GetPointer(int64(10))}).Error)
	setMediaTaskPrice(t, name, b.MediaPricing{Currency: "CNY", Mode: b.MediaBilled, Rates: []b.MediaRate{{Resolution: "4K", Price: "0.90", Reference: common.GetPointer(true)}}})
	body := `{"model":"` + name + `","input":{"prompt":"test","media":[{"type":"feature","url":"https://example.org/in.mp4"}]},"parameters":{"duration":10,"mode":"4k"}}`
	submitMediaTask(t, engine, constant.DashScopeVideoPath, body, http.StatusOK)
	service.RunTaskPollingOnce(t.Context(), nil)
	var task model.Task
	require.NoError(t, model.DB.First(&task).Error)
	require.NotNil(t, task.PrivateData.BillingContext.MediaBilling)
	assert.Equal(t, "settled", task.PrivateData.BillingContext.MediaBilling.Status)
	assert.Equal(t, 1285714, task.Quota)
}

func TestAgentSeedreamPriceAtSubmission(t *testing.T) {
	setupSalePricing(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.AgentSubmission{}, &model.AgentRequest{}, &model.AgentSession{}, &model.Model{}, &model.Vendor{}, &model.UserSubscription{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	oldFX := operation_setting.ModelExchangeRate()
	oldPass := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	t.Cleanup(func() {
		operation_setting.SetModelExchangeRate(oldFX)
		model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPass
		b.PublishMediaPricing(nil)
		model.InvalidatePricingCache()
	})
	operation_setting.SetModelExchangeRate(7)
	common.QuotaPerUnit = 500000
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	b.PublishMediaPricing(map[string]b.MediaPricing{"art": {Mode: b.MediaImage, Currency: "CNY", Rates: []b.MediaRate{{Layer: true, Price: "0.08"}}}})
	user := model.User{Username: "art-user", Group: "default", Status: common.UserStatusEnabled, Quota: 100000}
	require.NoError(t, db.Create(&user).Error)
	session, err := service.CreateLoginSession(user.Id, service.AgentLoginMethod, "127.0.0.1", "test")
	require.NoError(t, err)
	_, err = model.GetOrCreateAgentToken(user.Id)
	require.NoError(t, err)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "doubao-seedream-5-5", gjson.GetBytes(raw, "model").String())
		assert.Equal(t, "false", gjson.GetBytes(raw, "watermark").Raw)
		assert.Equal(t, "3", gjson.GetBytes(raw, "layer_decomposition_options.max_images").Raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"usage":{"generated_images":2,"input_images":1},"data":[{"size":"1536x1536","url":"https://example.org/bg.png"},{"size":"1024x1024","url":"https://example.org/layer.png"}]}`)
	}))
	defer server.Close()
	service.InitHttpClient()
	ch := model.Channel{Name: "Seedream", Models: "art", ModelMapping: common.GetPointer(`{"art":"doubao-seedream-5-5"}`), Type: constant.ChannelTypeVolcEngine, Key: "upstream", BaseURL: &server.URL, Group: "default", Status: common.ChannelStatusEnabled, OutputType: "image"}
	require.NoError(t, ch.Insert())
	model.InvalidatePricingCache()
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	req := httptest.NewRequest("POST", "/api/agent/v1/images/generations", strings.NewReader(`{"model":"art","prompt":"layers","image":"https://example.org/in.png","layer_decomposition":true,"layer_decomposition_options":{"max_images":3},"watermark":false}`))
	req.Header.Set("Authorization", "Bearer "+session.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "agent-seedream")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, 202, w.Code, w.Body.String())
	id := gjson.Get(w.Body.String(), "id").String()
	require.NotEmpty(t, id)
	b.PublishMediaPricing(map[string]b.MediaPricing{"art": {Mode: b.MediaImage, Currency: "CNY", Rates: []b.MediaRate{{Layer: true, Price: "0.90"}}}})
	operation_setting.SetModelExchangeRate(10)
	controller.RunAgentImage(id)
	controller.RunAgentImage(id)
	task, err := model.AgentMediaTask(user.Id, id, "image")
	require.NoError(t, err)
	require.EqualValues(t, model.TaskStatusSuccess, task.Status, task.FailReason)
	assert.Equal(t, 11429, task.Quota)
	assert.Equal(t, 1, calls)
}

func TestSeedanceNativeMediaSettlement(t *testing.T) {
	const name = "doubao-seedance-2-5"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, "4k", gjson.GetBytes(body, "resolution").String())
			assert.Equal(t, "false", gjson.GetBytes(body, "generate_audio").Raw)
			_, _ = io.WriteString(w, `{"id":"cgt-internal"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"cgt-internal","model":"doubao-seedance-2-5","status":"succeeded","content":{"video_url":"https://example.org/video.mp4"},"resolution":"4k","duration":4,"usage":{"completion_tokens":100000,"total_tokens":100000}}`)
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	ch := model.Channel{Type: constant.ChannelTypeVolcNative, Name: "Ark", BaseURL: &server.URL, Key: "upstream", Models: name, Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, ch.Insert())
	setMediaTaskPrice(t, name, b.MediaPricing{Currency: "CNY", Mode: b.MediaTokens, Rates: []b.MediaRate{{Resolution: "4K", Price: "77", Reference: common.GetPointer(false)}}})
	const body = `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"boat"}],"resolution":"4k","duration":4,"generate_audio":false}`
	w := submitMediaTask(t, engine, "/api/v3/contents/generations/tasks", body, http.StatusOK)
	assert.NotContains(t, w.Body.String(), "cgt-internal")
	service.RunTaskPollingOnce(t.Context(), nil)
	var task model.Task
	require.NoError(t, model.DB.First(&task).Error)
	require.NotNil(t, task.PrivateData.BillingContext.MediaBilling)
	assert.Equal(t, "settled", task.PrivateData.BillingContext.MediaBilling.Status)
	assert.Equal(t, constant.TaskActionTextGenerate, task.Action)
	assert.Equal(t, 550000, task.Quota)
}

func TestSeedreamNativePartialGroup(t *testing.T) {
	setupSalePricing(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.UserSubscription{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingOperation{}, &model.BillingEntry{}, &model.BillingHour{}, &model.CostAccountingSnapshot{}))
	fx := operation_setting.ModelExchangeRate()
	t.Cleanup(func() {
		b.PublishMediaPricing(nil)
		operation_setting.SetModelExchangeRate(fx)
		model.InvalidatePricingCache()
	})
	common.QuotaPerUnit = 500000
	operation_setting.SetModelExchangeRate(7)
	b.PublishMediaPricing(map[string]b.MediaPricing{"album": {Mode: b.MediaImage, Currency: "CNY", Rates: []b.MediaRate{{Price: "0.08"}}}})
	user := model.User{Username: "native", Status: common.UserStatusEnabled, Group: "default", Quota: 50000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "album", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 50000}
	require.NoError(t, db.Create(&token).Error)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "doubao-seedream-4-0-250828", gjson.GetBytes(raw, "model").String())
		assert.Equal(t, "3", gjson.GetBytes(raw, "sequential_image_generation_options.max_images").Raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"doubao-seedream-4-0-250828","usage":{"generated_images":1},"data":[{"url":"https://example.org/a.png","size":"2048x2048"},{"error":{"code":"filtered"}}]}`)
	}))
	defer server.Close()
	service.InitHttpClient()
	ch := model.Channel{Name: "native", Type: constant.ChannelTypeVolcNative, Models: "album", ModelMapping: common.GetPointer(`{"album":"doubao-seedream-4-0-250828"}`), BaseURL: &server.URL, Key: "secret", Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, ch.Insert())
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	req := httptest.NewRequest("POST", "/api/v3/images/generations", strings.NewReader(`{"model":"album","prompt":"test","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":3}}`))
	req.Header.Set("Authorization", "Bearer album")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Equal(t, "album", gjson.Get(w.Body.String(), "model").String())
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 50000-5714, user.Quota)
	assert.Equal(t, user.Quota, token.RemainQuota)
}

func TestMediaOrderRefundAndReview(t *testing.T) {
	const body = `{"model":"happywan","input":{"prompt":"test"},"parameters":{"duration":5,"resolution":"720P"}}`
	for _, tc := range []struct {
		name, terminal, status string
		quota                  int
	}{
		{"missing task id", "", "review", 250000},
		{"provider failure", `{"output":{"task_id":"test-id","task_status":"FAILED"}}`, "refunded", 0},
		{"contradictory usage", `{"output":{"task_id":"test-id","task_status":"SUCCEEDED","video_url":"https://example.org/out.mp4"},"usage":{"duration":10,"input_video_duration":0,"output_video_duration":2,"SR":720}}`, "review", 250000},
		{"missing usage", `{"output":{"task_id":"test-id","task_status":"SUCCEEDED","video_url":"https://example.org/out.mp4"}}`, "review", 250000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply, code := `{"output":{"task_id":"test-id","task_status":"PENDING"}}`, http.StatusOK
			if tc.terminal == "" {
				reply, code = `{"output":{"task_status":"PENDING"}}`, http.StatusBadGateway
			}
			var submits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					submits.Add(1)
					_, _ = io.WriteString(w, reply)
					return
				}
				_, _ = io.WriteString(w, tc.terminal)
			}))
			defer server.Close()
			engine := dashScopeTestRouter(t, server.URL)
			setMediaTaskPrice(t, "happywan", b.MediaPricing{Currency: "USD", Mode: b.MediaOutput, Rates: []b.MediaRate{{Price: "0.1"}}})
			submitMediaTask(t, engine, constant.DashScopeVideoPath, body, code)
			service.RunTaskPollingOnce(t.Context(), nil)
			service.RunTaskPollingOnce(t.Context(), nil)
			var task model.Task
			require.NoError(t, model.DB.First(&task).Error)
			assert.EqualValues(t, 1, submits.Load())
			if tc.terminal == "" {
				assert.EqualValues(t, model.TaskStatusUnknown, task.Status)
			}
			assert.Equal(t, tc.quota, task.Quota)
			require.NotNil(t, task.PrivateData.BillingContext.MediaBilling)
			assert.Equal(t, tc.status, task.PrivateData.BillingContext.MediaBilling.Status)
			var user model.User
			var token model.Token
			require.NoError(t, model.DB.First(&user, task.UserId).Error)
			require.NoError(t, model.DB.First(&token, task.PrivateData.TokenId).Error)
			assert.Equal(t, 100000000-tc.quota, user.Quota)
			assert.Equal(t, user.Quota, token.RemainQuota)
		})
	}
}

func TestKlingOfficialFieldsThroughVideoAPI(t *testing.T) {
	const name = "my-kling"
	const payload = `"contents":[{"type":"prompt","text":"follow @clip"},{"type":"feature_video","id":"clip","url":"https://example.org/ref.mp4"}],"settings":{"resolution":"4k","dynamic_range":"hdr","audio":"original","duration":10,"aspect_ratio":"16:9"},"options":{"watermark_info":{"enabled":false}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-bridge", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			assert.Equal(t, "/kling/omni-video/kling-4.0", r.URL.Path)
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, "{"+payload+"}", string(raw))
			_, _ = io.WriteString(w, `{"code":0,"data":{"id":"vendor-id","status":"submitted"}}`)
			return
		}
		assert.Equal(t, "/kling/tasks?task_ids=vendor-id", r.URL.RequestURI())
		_, _ = io.WriteString(w, `{"code":0,"data":[{"id":"vendor-id","status":"succeeded","outputs":[{"type":"video","url":"https://example.org/out.mp4","duration":"10.04","resolution":"4k","dynamic_range":"hdr"}],"usage":{"input_duration":"5.00","output_duration":"10"}}]}`)
	}))
	defer upstream.Close()
	engine := dashScopeTestRouter(t, upstream.URL)
	ch := model.Channel{Type: constant.ChannelTypeKling, Name: "Kling", Key: "sk-bridge", BaseURL: &upstream.URL, Models: name, ModelMapping: common.GetPointer(`{"my-kling":"kling-4.0"}`), Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, ch.Insert())
	setMediaTaskPrice(t, name, b.MediaPricing{Currency: "USD", Mode: b.MediaBilled, Rates: []b.MediaRate{{Resolution: "4K", Reference: common.GetPointer(true), Price: "0.10", HDRExtra: common.GetPointer("0.02")}}})
	w := submitMediaTask(t, engine, "/v1/videos", `{"model":"my-kling",`+payload+"}", http.StatusOK)
	id := gjson.GetBytes(w.Body.Bytes(), "id").String()
	require.NotEmpty(t, id)
	assert.NotContains(t, w.Body.String(), "vendor-id")
	service.RunTaskPollingOnce(t.Context(), nil)
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", id).First(&task).Error)
	require.NotNil(t, task.PrivateData.BillingContext)
	quote := task.PrivateData.BillingContext.MediaBilling
	require.NotNil(t, quote)
	require.Equal(t, "settled", quote.Status)
	require.NotNil(t, quote.Actual)
	assert.Equal(t, 20.0, quote.Actual.BilledSeconds)
	assert.Equal(t, 10.0, quote.Actual.OutputSeconds)
	assert.Equal(t, 1100000, task.Quota) // (20 × 0.10 + 10 × 0.02) × 500000
	read := httptest.NewRequest(http.MethodGet, "/v1/videos/"+id, nil)
	read.Header.Set("Authorization", "Bearer fixtureowner")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, read)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "completed", gjson.GetBytes(w.Body.Bytes(), "status").String())
	assert.Equal(t, name, gjson.GetBytes(w.Body.Bytes(), "model").String())
	assert.NotContains(t, w.Body.String(), "vendor-id")
}

func TestKling45DraftAndConversion(t *testing.T) {
	for _, direct := range []bool{true, false} {
		name := constant.DashScopeKling45Preview
		if direct {
			name = constant.Kling45Preview
		}
		t.Run(name, func(t *testing.T) {
			var posts atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost {
					n := posts.Add(1)
					body, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					if direct {
						if n == 1 {
							assert.Equal(t, "/kling/image-to-video/"+name, r.URL.Path)
							assert.Equal(t, "refer_image", gjson.GetBytes(body, "contents.1.type").String())
						} else {
							assert.Equal(t, "/kling/draft-to-video/"+name, r.URL.Path)
							assert.JSONEq(t, `{"draft_id":"vendor-draft","settings":{"resolution":"1080p"}}`, string(body))
						}
						fmt.Fprintf(w, `{"code":0,"data":{"id":"job-%d","status":"submitted"}}`, n)
					} else {
						assert.Equal(t, constant.DashScopeVideoPath, r.URL.Path)
						if n == 1 {
							assert.Equal(t, "480p", gjson.GetBytes(body, "parameters.resolution").String())
							assert.Equal(t, "false", gjson.GetBytes(body, "parameters.watermark").Raw)
						} else {
							assert.Equal(t, "vendor-draft", gjson.GetBytes(body, "input.draft_id").String())
							assert.False(t, gjson.GetBytes(body, "parameters.duration").Exists())
						}
						fmt.Fprintf(w, `{"output":{"task_id":"job-%d","task_status":"PENDING"}}`, n)
					}
					return
				}
				if direct {
					extra := `"resolution":"1080p"`
					if posts.Load() == 1 {
						extra = `"id":"vendor-draft","expires_at":4102444800000`
					}
					fmt.Fprintf(w, `{"code":0,"data":[{"id":%q,"status":"succeeded","outputs":[{"type":"video","url":"https://example.org/out.mp4","duration":"35.04",%s}],"usage":{"input_duration":"0","output_duration":"35"}}]}`, r.URL.Query().Get("task_ids"), extra)
				} else {
					extra, sr := "", "1080"
					if posts.Load() == 1 {
						extra, sr = `,"id":"vendor-draft"`, "480"
					}
					fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"https://example.org/out.mp4"%s},"usage":{"SR":%q,"duration":35,"output_video_duration":35,"input_video_duration":0,"audio":true,"video_count":1}}`, strings.TrimPrefix(r.URL.Path, constant.DashScopeTasksPath), extra, sr)
				}
			}))
			defer upstream.Close()
			engine := dashScopeTestRouter(t, upstream.URL)
			ch := model.Channel{Type: constant.ChannelTypeAli, Name: "preview", Key: "sk-bridge", BaseURL: &upstream.URL, Models: name, Group: "default", Status: common.ChannelStatusEnabled}
			path, query, idField, draftField := constant.DashScopeVideoPath, constant.DashScopeTasksPath, "output.task_id", "output.id"
			create := `{"model":"` + name + `","input":{"prompt":"waves"},"parameters":{"resolution":"480p","watermark":false}}`
			if direct {
				ch.Type = constant.ChannelTypeKling
				path, query, idField, draftField = "/v1/videos", "/kling/tasks?task_ids=", "id", "data.0.outputs.0.id"
				create = `{"model":"` + name + `","contents":[{"type":"prompt","text":"move @a"},{"type":"refer_image","id":"a","url":"https://example.org/in.png"}],"settings":{"resolution":"480p"}}`
			}
			require.NoError(t, ch.Insert())
			setMediaTaskPrice(t, name, b.MediaPricing{Currency: "USD", Mode: b.MediaOutput, Rates: []b.MediaRate{{Resolution: "480P", Price: "0.1"}, {Resolution: "1080P", Price: "0.3"}}})
			w := submitMediaTask(t, engine, path, create, 200)
			id := gjson.GetBytes(w.Body.Bytes(), idField).String()
			require.NotEmpty(t, id)
			if !direct {
				read := httptest.NewRequest("GET", query+id, nil)
				read.Header.Set("Authorization", "Bearer fixtureowner")
				w = httptest.NewRecorder()
				engine.ServeHTTP(w, read)
				require.Equal(t, 200, w.Code, w.Body.String())
				require.Equal(t, "PENDING", gjson.GetBytes(w.Body.Bytes(), "output.task_status").String())
			}
			service.RunTaskPollingOnce(t.Context(), nil)
			var task model.Task
			err := model.DB.Where("task_id = ?", id).First(&task).Error
			require.NoError(t, err)
			assert.NotContains(t, string(task.Data), "vendor-draft")
			require.NotNil(t, task.PrivateData.Draft)
			require.Equal(t, "settled", task.PrivateData.BillingContext.MediaBilling.Status)
			assert.Equal(t, 45.0, task.PrivateData.BillingContext.MediaBilling.Reserved.OutputSeconds)
			assert.Equal(t, 1750000, task.Quota)
			read := httptest.NewRequest("GET", query+id, nil)
			read.Header.Set("Authorization", "Bearer fixtureowner")
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, read)
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Equal(t, id, gjson.GetBytes(w.Body.Bytes(), draftField).String(), w.Body.String())
			assert.NotContains(t, w.Body.String(), "vendor-draft")
			convert := `{"model":"` + name + `","input":{"draft_id":"` + id + `"}}`
			if direct {
				path = "/draft-to-video/" + name
				convert = `{"draft_id":"` + id + `","settings":{"resolution":"1080p"}}`
			}
			other := httptest.NewRequest("POST", path, strings.NewReader(convert))
			other.Header.Set("Authorization", "Bearer fixtureother")
			other.Header.Set("Content-Type", "application/json")
			other.Header.Set("X-DashScope-Async", "enable")
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, other)
			require.Equal(t, 400, w.Code, w.Body.String())
			submitMediaTask(t, engine, path, convert, 200)
			service.RunTaskPollingOnce(t.Context(), nil)
			var final model.Task
			require.NoError(t, model.DB.Last(&final).Error)
			require.Equal(t, "settled", final.PrivateData.BillingContext.MediaBilling.Status)
			assert.Equal(t, 35.0, final.PrivateData.BillingContext.MediaBilling.Reserved.OutputSeconds)
			assert.Equal(t, 5250000, final.Quota)
			assert.Nil(t, final.PrivateData.Draft)
			task.PrivateData.Draft.ExpiresAt = 1
			require.NoError(t, model.DB.Model(&task).Update("private_data", task.PrivateData).Error)
			submitMediaTask(t, engine, path, convert, 400)
			assert.EqualValues(t, 2, posts.Load())
		})
	}
}
