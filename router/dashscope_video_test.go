package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func dashScopeTestRouter(t *testing.T, server string) *gin.Engine {
	t.Helper()
	setupRelayRouterTestDB(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Task{}, &model.TaskRequestBody{}, &model.AssetWebhookEndpoint{}, &model.AssetWebhookDelivery{}, &model.Log{}, &model.BillingAccount{}, &model.BillingAccountEvent{}, &model.BillingEntry{}, &model.BillingHour{}, &model.BillingOperation{}, &model.BillingStatement{}, &model.StorageObject{}, &model.StoragePolicy{}, &model.StorageProfile{}, &model.StorageCredential{}, &model.UserSubscription{}, &model.CostAccountingSnapshot{}))
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	oldModes, oldPrices := settings.BillingMode, settings.VideoPricing
	prevFactory, prevLimit, prevCache, prevBatch, prevUnit := service.GetTaskAdaptorFunc, constant.TaskQueryLimit, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	t.Cleanup(func() {
		settings.BillingMode, settings.VideoPricing = oldModes, oldPrices
		service.GetTaskAdaptorFunc, constant.TaskQueryLimit, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = prevFactory, prevLimit, prevCache, prevBatch, prevUnit
		model.InvalidatePricingCache()
	})
	constant.TaskQueryLimit = 100
	common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false
	common.QuotaPerUnit = 500000
	service.InitHttpClient()
	service.GetTaskAdaptorFunc = func(p constant.TaskPlatform) service.TaskPollingAdaptor { return relay.GetTaskAdaptor(p) }
	settings.BillingMode = map[string]string{}
	settings.VideoPricing = map[string]billing_setting.VideoPricingConfig{}
	for _, name := range []string{"owner", "other"} {
		u := model.User{Username: name, AffCode: name, Status: common.UserStatusEnabled, Group: "default", Quota: 100000000}
		require.NoError(t, db.Create(&u).Error)
		require.NoError(t, db.Create(&model.Token{UserId: u.Id, Key: "fixture" + name, Status: common.TokenStatusEnabled, Group: "default", ExpiredTime: -1, RemainQuota: 100000000}).Error)
	}
	for _, kind := range []int{constant.ChannelTypeAli, constant.ChannelTypeBGWHCM} {
		names := []string{"happywan", "wan3.0-video", "future-video-1080p"}
		if kind == constant.ChannelTypeBGWHCM {
			names = []string{"happywan-prime", "wan3.0-video-prime"}
		}
		ch := model.Channel{Type: kind, Name: "native", Key: "upstream-fixture", BaseURL: &server, Models: strings.Join(names, ","), Group: "default", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&ch).Error)
		for _, name := range names {
			require.NoError(t, db.Create(&model.Ability{Group: "default", ChannelId: ch.Id, Model: name, Enabled: true, Weight: 10, Priority: common.GetPointer(int64(10))}).Error)
			settings.BillingMode[name] = billing_setting.BillingModeVideoPerSecond
			settings.VideoPricing[name] = billing_setting.VideoPricingConfig{OutputPricePerSecond: common.GetPointer(0.1), InputVideoPricePerSecond: common.GetPointer(0.04)}
		}
	}
	engine := gin.New()
	SetVideoRouter(engine)
	return engine
}

func TestDashScopeNativeVideo(t *testing.T) {
	var posts, gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer upstream-fixture", r.Header.Get("Authorization"))
		if r.Method == http.MethodPost {
			posts.Add(1)
			assert.Equal(t, constant.DashScopeVideoPath, r.URL.Path)
			assert.Equal(t, "enable", r.Header.Get("X-DashScope-Async"))
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			name := gjson.GetBytes(raw, "model").String()
			params := gjson.GetBytes(raw, "parameters")
			assert.Equal(t, "false", params.Get("audio").Raw)
			assert.True(t, params.Get("watermark").Bool())
			assert.Equal(t, "1080P", params.Get("resolution").String())
			if name == "future-video" {
				assert.Contains(t, []int64{45, -1}, params.Get("duration").Int())
				assert.True(t, params.Get("return_last_frame").Bool())
				assert.Equal(t, "0", params.Get("seed").Raw)
				assert.False(t, params.Get("prompt_extend").Exists())
			} else if strings.HasPrefix(name, "happywan") {
				assert.EqualValues(t, -1, params.Get("duration").Int())
				assert.True(t, params.Get("return_last_frame").Bool())
				assert.Equal(t, "mov", params.Get("output_format").String())
			} else {
				assert.EqualValues(t, 5, params.Get("duration").Int())
				assert.Equal(t, "0", params.Get("seed").Raw)
				assert.Equal(t, "false", params.Get("prompt_extend").Raw)
			}
			fmt.Fprintf(w, `{"request_id":"private","output":{"task_id":"vendor-%d","task_status":"PENDING"}}`, posts.Load())
			return
		}
		gets.Add(1)
		id := strings.TrimPrefix(r.URL.Path, constant.DashScopeTasksPath)
		fmt.Fprintf(w, `{"request_id":"private","output":{"task_id":%q,"task_status":"SUCCEEDED","submit_time":"2026-12-15 09:00:00.000","scheduled_time":"2026-12-15 09:00:01.000","end_time":"2026-12-15 09:01:00.000","orig_prompt":"boat","video_url":"https://example.com/v.mov","last_frame_url":"https://example.com/end.jpg","output_format":"mov","internal":99},"usage":{"duration":2,"video_count":1,"input_video_duration":0,"output_video_duration":2,"fps":24,"ratio":"1259:540","SR":1080,"served_model":"happywan","balance":999}}`, id)
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	do := func(method, path, body, user string, want int) gjson.Result {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture"+user)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DashScope-Async", "enable")
		engine.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "vendor-")
		assert.NotContains(t, rec.Body.String(), "private")
		assert.NotContains(t, rec.Body.String(), "balance")
		assert.NotContains(t, rec.Body.String(), "internal")
		data := gjson.Parse(rec.Body.String())
		assert.NotEmpty(t, data.Get("request_id").String())
		if want >= 400 {
			assert.NotEmpty(t, data.Get("code").String())
			assert.NotEmpty(t, data.Get("message").String())
		}
		return data
	}
	for _, name := range []string{"happywan", "happywan-prime", "wan3.0-video", "wan3.0-video-prime", "future-video", "future-video-1080p"} {
		params := `"prompt_extend":false,"seed":0`
		if name == "future-video" {
			params = `"duration":45,"return_last_frame":true,"seed":0`
		} else if name == "future-video-1080p" {
			params = `"duration":-1,"return_last_frame":true,"seed":0`
		}
		if strings.HasPrefix(name, "happywan") {
			params = `"return_last_frame":true,"output_format":"mov"`
		}
		data := do("POST", constant.DashScopeVideoPath, fmt.Sprintf(`{"model":%q,"input":{"prompt":"boat","extend_prompt":true,"function":"video-synthesis"},"parameters":{"audio":false,"watermark":true,%s}}`, name, params), "owner", 200)
		require.Equal(t, "PENDING", data.Get("output.task_status").String())
		id := data.Get("output.task_id").String()
		require.NotEmpty(t, id)
		path := constant.DashScopeTasksPath + id
		do("GET", path, "", "other", 404)
		for _, settled := range []bool{false, true} {
			if settled {
				service.RunTaskPollingOnce(context.Background(), nil)
			}
			data = do("GET", path, "", "owner", 200)
			assert.Equal(t, id, data.Get("output.task_id").String())
			assert.Equal(t, "SUCCEEDED", data.Get("output.task_status").String())
			assert.Equal(t, "https://example.com/end.jpg", data.Get("output.last_frame_url").String())
			assert.Equal(t, "1259:540", data.Get("usage.ratio").String())
			assert.EqualValues(t, 24, data.Get("usage.fps").Int())
			var task model.Task
			require.NoError(t, model.DB.Where("task_id = ?", id).First(&task).Error)
			if settled {
				assert.Equal(t, "settled", task.PrivateData.BillingContext.VideoBilling.SettlementStatus)
				assert.Equal(t, 100000, task.Quota)
			} else {
				assert.EqualValues(t, model.TaskStatusQueued, task.Status)
				if strings.HasPrefix(name, "future-video") {
					assert.Equal(t, 2250000, task.Quota) // 45s reserved, 2s settled.
				}
			}
		}
	}
	for _, body := range []string{
		`{"model":"future-video","input":{"prompt":"boat"},"parameters":{"duration":46}}`,
		`{"model":"future-video-1080p","input":{"prompt":"boat"},"parameters":{"resolution":"720P"}}`,
		`{"model":"happywan","input":{"prompt":"boat"},"parameters":{"duration":46}}`,
		`{"model":"wan3.0-video","input":{"prompt":"boat"},"parameters":{"duration":31}}`,
		`{"model":"happywan","input":{"prompt":"boat"},"parameters":{"n":2}}`,
		`{"model":"happywan","input":{"prompt":"boat"},"metadata":{"parameters":{"duration":2}}}`,
	} {
		do("POST", constant.DashScopeVideoPath, body, "owner", 400)
	}
	missingHeader := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, constant.DashScopeVideoPath, strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer fixtureowner")
	engine.ServeHTTP(missingHeader, request)
	assert.Equal(t, http.StatusBadRequest, missingHeader.Code)
	assert.Equal(t, "InvalidParameter", gjson.GetBytes(missingHeader.Body.Bytes(), "code").String())
	do("GET", constant.DashScopeTasksPath+"missing", "", "bad", 401)
	assert.EqualValues(t, 6, posts.Load())
	assert.EqualValues(t, 6, gets.Load())
}

func TestDashScopeAliasAndFailedJob(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			assert.Equal(t, "happywan", gjson.GetBytes(raw, "model").String())
			assert.Equal(t, "720P", gjson.GetBytes(raw, "parameters.resolution").String())
			assert.Equal(t, "reference_image", gjson.GetBytes(raw, "input.media.0.type").String())
			assert.Equal(t, "reference", gjson.GetBytes(raw, "parameters.reference_task_type").String())
			_, _ = io.WriteString(w, `{"output":{"task_id":"vendor-rejected","task_status":"PENDING"}}`)
			return
		}
		if hits.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"output":{"task_id":"vendor-rejected","task_status":"UNKNOWN"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"output":{"task_id":"vendor-rejected","task_status":"FAILED","code":"DataInspectionFailed","message":"task vendor-rejected failed"}}`)
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	const alias = "happywan-720p"
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("model = ?", "happywan").Update("model", alias).Error)
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	settings.BillingMode[alias] = billing_setting.BillingModeVideoPerSecond
	settings.VideoPricing[alias] = settings.VideoPricing["happywan"]
	do := func(method, path, body string) gjson.Result {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixtureowner")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DashScope-Async", "enable")
		engine.ServeHTTP(rec, req)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "vendor-rejected")
		return gjson.Parse(rec.Body.String())
	}
	data := do("POST", constant.DashScopeVideoPath, `{"model":"happywan","input":{"media":[{"type":"reference_image","url":"https://example.com/image.jpg"}]},"parameters":{"duration":2,"resolution":"720P","reference_task_type":"reference"}}`)
	id := data.Get("output.task_id").String()
	require.NotEmpty(t, id)
	var saved model.Task
	require.NoError(t, model.DB.Where("task_id = ?", id).First(&saved).Error)
	require.Equal(t, alias, saved.Properties.OriginModelName)
	require.Equal(t, 100000, saved.Quota)
	unknown := do("GET", constant.DashScopeTasksPath+id, "")
	assert.Equal(t, "UNKNOWN", unknown.Get("output.task_status").String())
	service.RunTaskPollingOnce(context.Background(), nil)
	failed := do("GET", constant.DashScopeTasksPath+id, "")
	assert.Equal(t, "FAILED", failed.Get("output.task_status").String())
	assert.Equal(t, "DataInspectionFailed", failed.Get("output.code").String())
	assert.False(t, failed.Get("usage").Exists())
	var user model.User
	require.NoError(t, model.DB.First(&user, saved.UserId).Error)
	assert.Equal(t, 100000000, user.Quota)
	assert.EqualValues(t, 2, hits.Load())
}

func TestDashScopePrimeHDR(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			seq := posts.Add(1)
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.Equal(t, "4K", gjson.GetBytes(raw, "parameters.resolution").String())
			assert.Equal(t, "DCI", gjson.GetBytes(raw, "parameters.ratio").String())
			assert.Equal(t, "hdr", gjson.GetBytes(raw, "parameters.dynamic_range").String())
			fmt.Fprintf(w, `{"output":{"task_id":"vendor-hdr-%d","task_status":"PENDING"}}`, seq)
			return
		}
		fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"https://example.com/movie.mp4"},"usage":{"duration":2,"input_video_duration":0,"output_video_duration":2,"SR":2160,"dynamic_range":"hdr","ratio":"17:9","fps":24,"video_count":1}}`, strings.TrimPrefix(r.URL.Path, constant.DashScopeTasksPath))
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	rates := map[string]billing_setting.VideoPerSecondRate{"4K": {OutputPricePerSecond: 0.2}}
	settings.VideoPricing["happywan-prime"] = billing_setting.VideoPricingConfig{Resolutions: rates}
	do := func(t *testing.T, method, path, body string, want int) gjson.Result {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixtureowner")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DashScope-Async", "enable")
		engine.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
		return gjson.Parse(rec.Body.String())
	}
	const body = `{"model":"happywan-prime","input":{"prompt":"lake"},"parameters":{"duration":2,"resolution":"4K","ratio":"DCI","dynamic_range":"hdr"}}`
	do(t, "POST", constant.DashScopeVideoPath, body, 400)
	require.Zero(t, posts.Load())
	rates["4K HDR"] = billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.3}
	for _, tc := range []struct{ path, query, body, idPath, usagePath string }{
		{constant.DashScopeVideoPath, constant.DashScopeTasksPath, body, "output.task_id", "usage"},
		{"/v1/video/generations", "/v1/video/generations/", body, "id", "data.usage"},
		{"/v1/videos", "/v1/videos/", `{"model":"happywan-prime","prompt":"lake","size":"4096x2160","seconds":"2","metadata":{"parameters":{"dynamic_range":"hdr"}}}`, "id", "metadata.usage"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			id := do(t, "POST", tc.path, tc.body, 200).Get(tc.idPath).String()
			require.NotEmpty(t, id)
			service.RunTaskPollingOnce(context.Background(), nil)
			usage := do(t, "GET", tc.query+id, "", 200).Get(tc.usagePath)
			assert.Equal(t, "hdr", usage.Get("dynamic_range").String())
			assert.EqualValues(t, 2160, usage.Get("SR").Int())
			var saved model.Task
			require.NoError(t, model.DB.Where("task_id = ?", id).First(&saved).Error)
			assert.Equal(t, 300000, saved.Quota)
			assert.Equal(t, "4K HDR", saved.PrivateData.BillingContext.VideoBilling.ActualResolution)
		})
	}
}

func TestDashScopeSharedChannelResolutionOverride(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "happywan-prime", gjson.GetBytes(raw, "model").String())
		assert.Equal(t, "720P", gjson.GetBytes(raw, "parameters.resolution").String())
		assert.False(t, gjson.GetBytes(raw, "metadata").Exists())
		fmt.Fprintf(w, `{"output":{"task_id":"vendor-%d","task_status":"PENDING"}}`, posts.Add(1))
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	const alias = "happywan-prime-720p"
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("model = ?", "happywan").Update("model", alias).Error)
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	settings.BillingMode[alias] = billing_setting.BillingModeVideoPerSecond
	settings.VideoPricing[alias] = settings.VideoPricing["happywan"]
	const resolution = `{"path":"metadata.parameters.resolution","mode":"set","value":"720P","conditions":[{"path":"model","mode":"full","value":"happywan-prime-720p"}]}`
	const native = `{"model":"happywan-prime-720p","input":{"prompt":"lake"},"parameters":{"duration":5}}`
	for _, tc := range []struct {
		name, path, body, extra string
		want                    int
	}{
		{"native alias", constant.DashScopeVideoPath, native, "", 200},
		{"both override paths", constant.DashScopeVideoPath, native, `,{"path":"parameters.resolution","mode":"set","value":"720P"}`, 200},
		{"generic video", "/v1/videos", `{"model":"happywan-prime-720p","prompt":"lake","seconds":"5"}`, "", 200},
		{"reject client metadata", constant.DashScopeVideoPath, `{"model":"happywan-prime-720p","input":{"prompt":"lake"},"metadata":{"parameters":{"resolution":"720P"}}}`, "", 400},
		{"reject unexpected override", constant.DashScopeVideoPath, native, `,{"path":"metadata.parameters.duration","mode":"set","value":12}`, 400},
		{"reject conflicting tier", constant.DashScopeVideoPath, `{"model":"happywan-prime-720p","input":{"prompt":"lake"},"parameters":{"duration":5,"resolution":"1080P"}}`, "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("type = ?", constant.ChannelTypeAli).Updates(map[string]any{
				"model_mapping":  `{"happywan-prime-720p":"happywan-prime"}`,
				"param_override": `{"operations":[` + resolution + tc.extra + `]}`,
			}).Error)
			before := posts.Load()
			submitMediaTask(t, engine, tc.path, tc.body, tc.want)
			if tc.want != 200 {
				assert.Equal(t, before, posts.Load())
				return
			}
			require.Equal(t, before+1, posts.Load())
			var task model.Task
			require.NoError(t, model.DB.Last(&task).Error)
			assert.Equal(t, alias, task.Properties.OriginModelName)
			assert.Equal(t, 250000, task.Quota)
		})
	}
}
