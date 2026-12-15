package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type videoTestRoundTripper func(*http.Request) (*http.Response, error)

func (fn videoTestRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func useInMemoryUpstream(t *testing.T, handler http.Handler) string {
	t.Helper()
	client := service.GetHttpClient()
	orig := client.Transport
	client.Transport = videoTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	t.Cleanup(func() { client.Transport = orig })
	return "http://mock-upstream.internal"
}

func setupVideoBillingConfig(t *testing.T) *billing_setting.BillingSetting {
	t.Helper()
	bs := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	prevModes, prevVideo, prevQPU := bs.BillingMode, bs.VideoPricing, common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		bs.BillingMode, bs.VideoPricing, common.QuotaPerUnit = prevModes, prevVideo, prevQPU
		model.InvalidatePricingCache()
	})
	return bs
}

func submitVideoTask(t *testing.T, path, body string, user *model.User, token *model.Token, ch *model.Channel, modelName string) *httptest.ResponseRecorder {
	t.Helper()
	c, rec := newBGWHCMSubmitContext(t, path, body, user, token, ch, user.Group, modelName)
	common.SetContextKey(c, common.RequestIdKey, "req-"+common.GetUUID())
	RelayTask(c)
	return rec
}

func TestOptionAndPricingAPIForVideoPerSecond(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	setupVideoBillingConfig(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	prevOptionMap := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = prevOptionMap })

	putOption := func(key, value string) map[string]any {
		payload, _ := common.Marshal(map[string]any{"key": key, "value": value})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		UpdateOption(c)
		var out map[string]any
		_ = common.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	assert.Equal(t, false, putOption(billing_setting.VideoPricingOptionKey, `{"happywan":{"resolutions":{"720P":{"output_price_per_second":-0.1,"input_video_price_per_second":0.02}}}}`)["success"])
	assert.Equal(t, true, putOption(billing_setting.BillingModeOptionKey, `{"happywan":"video_per_second"}`)["success"])
	assert.Equal(t, true, putOption(billing_setting.VideoPricingOptionKey, `{"happywan":{"resolutions":{"480P":{"output_price_per_second":0.05,"input_video_price_per_second":0.02},"720P":{"output_price_per_second":0.1,"input_video_price_per_second":0.04}}}}`)["success"])
	assert.True(t, relayhelper.HasModelBillingConfig("happywan"))

	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "happywan", ChannelId: 1, Enabled: true}).Error)
	model.InvalidatePricingCache()
	var found *model.Pricing
	for _, p := range model.GetPricing() {
		if p.ModelName == "happywan" {
			cp := p
			found = &cp
			break
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, billing_setting.BillingModeVideoPerSecond, found.BillingMode)
	require.NotNil(t, found.VideoPricing)
	assert.InDelta(t, 0.10, found.VideoPricing.Resolutions["720P"].OutputPricePerSecond, 1e-6)
	assert.InDelta(t, 0.04, found.VideoPricing.Resolutions["720P"].InputVideoPricePerSecond, 1e-6)
}

func TestVideoInputBillingEndToEnd(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	ossDriver := seedBGWHCMRelayStoragePolicy(t, db, true)
	bs.BillingMode = map[string]string{
		"happywan":          billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video-480p": billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video-720p": billing_setting.BillingModeVideoPerSecond,
	}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		"happywan":          {Resolutions: map[string]billing_setting.VideoPerSecondRate{"720P": {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04}}},
		"wan3.0-video-480p": {Resolutions: map[string]billing_setting.VideoPerSecondRate{"480P": {OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02}}},
		"wan3.0-video-720p": {Resolutions: map[string]billing_setting.VideoPerSecondRate{"720P": {OutputPricePerSecond: 0.12, InputVideoPricePerSecond: 0.05}}},
	}

	publicRefMP4 := testmedia.MP4(1000, 3200, 0, 1280, 720, false, 0) // 3.20s
	base64RefMP4 := testmedia.MP4(1000, 4350, 0, 1280, 720, false, 0) // 4.35s
	base64VideoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(base64RefMP4)
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	audioMP3URI := "data:audio/mp3;base64," + base64.StdEncoding.EncodeToString([]byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02})

	var mu sync.Mutex
	var aliSubmitted []byte
	aliSeq := 0
	upstreamBaseURL := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/public/ref.mp4":
			http.ServeContent(w, r, "ref.mp4", time.Unix(0, 0), bytes.NewReader(publicRefMP4))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			aliSeq++
			id := fmt.Sprintf("ali-up-%d", aliSeq)
			if aliSeq == 1 {
				aliSubmitted = append([]byte(nil), raw...)
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"request_id":"r-%s","output":{"task_id":%q,"task_status":"PENDING"}}`, id, id)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream.internal/ali-out.mp4"},"usage":{"duration":6.25,"output_video_duration":6.25,"input_video_duration":0.0,"SR":720}}`, id)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	system_setting.GetFetchSetting().AllowPrivateIp = true

	user, token, _ := seedBGWHCMTestEntities(t, db, 20_000_000, 20_000_000, "default", upstreamBaseURL, "bgw-key")
	aliMapping := `{"wan3.0-video-480p":"wan3.0-video"}`
	aliCh := &model.Channel{Type: constant.ChannelTypeAli, Name: "Ali_HappyWan", Key: "ali-key", BaseURL: &upstreamBaseURL, Models: "happywan,wan3.0-video-480p", Group: "default", Status: common.ChannelStatusEnabled, ModelMapping: &aliMapping, CostDiscount: "0.6"}
	aliCh.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(aliCh).Error)

	// 1. Mixed URL (3.20s) + Base64 video (4.35s) + image/audio Base64 + auto duration (-1)
	publicURL := upstreamBaseURL + "/public/ref.mp4?token=pub-secret"
	recHW := submitVideoTask(t, "/v1/videos", fmt.Sprintf(`{"model":"happywan","input":{"prompt":"mixed refs","media":[{"type":"reference_image","url":%q},{"type":"reference_video","url":%q},{"type":"reference_video","url":%q},{"type":"reference_audio","url":%q}]},"parameters":{"resolution":"720P","duration":-1}}`, pngURI, publicURL, base64VideoURI, audioMP3URI), user, token, aliCh, "happywan")
	require.Equal(t, http.StatusOK, recHW.Code, recHW.Body.String())
	assert.Equal(t, 1, ossDriver.putCount, "only data:video should upload to OSS")

	hwID := gjson.GetBytes(recHW.Body.Bytes(), "id").String()
	var taskHW model.Task
	require.NoError(t, db.Where("task_id = ?", hwID).First(&taskHW).Error)
	// Pre-consume: 45s * $0.10 + (3.20 + 4.35)s * $0.04 = $4.802 = 2,401,000
	assert.Equal(t, 2_401_000, taskHW.Quota)
	assert.InDelta(t, 7.55, taskHW.PrivateData.BillingContext.VideoBilling.ProbedInputVideoSeconds, 1e-6)
	assert.Equal(t, pngURI, gjson.GetBytes(aliSubmitted, "input.media.0.url").String())
	assert.Equal(t, publicURL, gjson.GetBytes(aliSubmitted, "input.media.1.url").String())
	assert.NoError(t, storageService.ValidateSignedHTTPSURL(gjson.GetBytes(aliSubmitted, "input.media.2.url").String()))
	assert.Equal(t, audioMP3URI, gjson.GetBytes(aliSubmitted, "input.media.3.url").String())

	snaps, foundSnap, err := model.GetArchivedRequestSnapshots(hwID, "")
	require.NoError(t, err)
	require.True(t, foundSnap)
	assert.NotContains(t, string(snaps.Upstream), "live-sig-1")
	assert.NotContains(t, string(snaps.Upstream), "LTAI-live")
	assert.NotContains(t, string(snaps.Upstream), "pub-secret")

	// 2. Resolution alias omitting resolution sends 720P -> bills sibling 720P (300,000), not 480P (125,000).
	recAlias := submitVideoTask(t, "/v1/video/generations", `{"model":"wan3.0-video-480p","input":{"prompt":"no res"}}`, user, token, aliCh, "wan3.0-video-480p")
	require.Equal(t, http.StatusOK, recAlias.Code, recAlias.Body.String())
	var taskAlias model.Task
	require.NoError(t, db.Where("task_id = ?", gjson.GetBytes(recAlias.Body.Bytes(), "id").String()).First(&taskAlias).Error)
	assert.Equal(t, "720P", taskAlias.PrivateData.BillingContext.VideoBilling.SentResolution)
	assert.Equal(t, 300_000, taskAlias.Quota)

	service.RunTaskPollingOnce(context.Background(), nil)

	require.NoError(t, db.First(&taskHW, taskHW.ID).Error)
	// Final delta: 6.25s * $0.10 + 7.55s * $0.04 = $0.927 = 463,500 (vendor returned 0 input -> probed fallback)
	assert.Equal(t, 463_500, taskHW.Quota)
	assert.Equal(t, "settled", taskHW.PrivateData.BillingContext.VideoBilling.SettlementStatus)
	assert.Equal(t, "probed_input_media", taskHW.PrivateData.BillingContext.VideoBilling.ActualInputSource)
}

func TestAliBase64StagingFailureRefundsAndSkipsRetry(t *testing.T) {
	videoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(testmedia.MP4(1000, 4350, 0, 1280, 720, false, 0))
	reqBody := fmt.Sprintf(`{"model":"happywan","input":{"prompt":"fail staging","media":[{"type":"reference_video","url":%q}]},"parameters":{"resolution":"720P","duration":5}}`, videoURI)

	for _, tc := range []struct {
		name       string
		enabled    bool
		failPut    bool
		wantStatus int
		wantCode   string
		wantPuts   int
	}{
		{name: "OSS disabled", enabled: false, wantStatus: http.StatusServiceUnavailable, wantCode: "base64_staging_unavailable", wantPuts: 0},
		{name: "OSS upload failed", enabled: true, failPut: true, wantStatus: http.StatusBadGateway, wantCode: "base64_staging_failed", wantPuts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupBGWHCMIntegrationTest(t)
			bs := setupVideoBillingConfig(t)
			bs.BillingMode = map[string]string{"happywan": billing_setting.BillingModeVideoPerSecond}
			bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{"happywan": {Resolutions: map[string]billing_setting.VideoPerSecondRate{"720P": {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04}}}}

			driver := seedBGWHCMRelayStoragePolicy(t, db, tc.enabled)
			driver.failPut = tc.failPut
			common.RetryTimes = 2

			upstreamCalls := 0
			baseURL := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstreamCalls++
				w.WriteHeader(http.StatusOK)
			}))

			user, token, _ := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "default", baseURL, "unused")
			ch1 := &model.Channel{Type: constant.ChannelTypeAli, Name: "Ali1", Key: "k1", BaseURL: &baseURL, Models: "happywan", Group: "default", Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(10)), Weight: common.GetPointer(uint(10))}
			ch2 := &model.Channel{Type: constant.ChannelTypeAli, Name: "Ali2", Key: "k2", BaseURL: &baseURL, Models: "happywan", Group: "default", Status: common.ChannelStatusEnabled, Priority: common.GetPointer(int64(5)), Weight: common.GetPointer(uint(10))}
			require.NoError(t, db.Create(ch1).Error)
			require.NoError(t, db.Create(ch2).Error)
			for _, ch := range []*model.Channel{ch1, ch2} {
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "happywan", ChannelId: ch.Id, Enabled: true, Priority: ch.Priority, Weight: 10}).Error)
			}

			rec := submitVideoTask(t, "/v1/videos", reqBody, user, token, ch1, "happywan")
			assert.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantCode, gjson.GetBytes(rec.Body.Bytes(), "code").String())
			assert.Zero(t, upstreamCalls, "must never call upstream on staging failure")
			assert.Equal(t, tc.wantPuts, driver.putCount, "must not retry across backup channels")
			require.Eventually(t, func() bool {
				var u model.User
				var tk model.Token
				return db.First(&u, user.Id).Error == nil && db.First(&tk, token.Id).Error == nil && u.Quota == 5_000_000 && tk.RemainQuota == 5_000_000
			}, 2*time.Second, 10*time.Millisecond, "full wallet and token pre-consume must be refunded")
		})
	}
}

func TestBGWHCMHappyWanMappingOverrideAndSettlement(t *testing.T) {
	t.Run("legacy USD", func(t *testing.T) { checkHappyWanSettlement(t, "", 0.10, 0.04) })
	t.Run("CNY with exchange rate change", func(t *testing.T) { checkHappyWanSettlement(t, "CNY", 0.70, 0.28) })
}

func checkHappyWanSettlement(t *testing.T, currency string, output, input float64) {
	prev := operation_setting.USDExchangeRate
	t.Cleanup(func() { operation_setting.USDExchangeRate = prev })
	operation_setting.USDExchangeRate = 7
	const alias = "bgwhcm-happywan-prime-480p"
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	bs.BillingMode = map[string]string{alias: billing_setting.BillingModeVideoPerSecond}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		alias: {Currency: currency, Resolutions: map[string]billing_setting.VideoPerSecondRate{
			"480P": {OutputPricePerSecond: output, InputVideoPricePerSecond: input},
		}},
	}
	ref := testmedia.MP4(1000, 3200, 0, 832, 480, false, 0)
	out := testmedia.ConstantRateMP4(6250, 854, 480, 150, 24)
	var outputProbes int
	vendorID := "prime-" + common.GetUUID()
	base := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.True(t, gjson.GetBytes(raw, "parameters.return_last_frame").Bool())
			assert.Equal(t, "false", gjson.GetBytes(raw, "parameters.watermark").Raw)
			assert.Equal(t, "happywan-prime", gjson.GetBytes(raw, "model").String())
			assert.EqualValues(t, -1, gjson.GetBytes(raw, "parameters.duration").Int())
			assert.Equal(t, "480P", gjson.GetBytes(raw, "parameters.resolution").String())
			assert.Equal(t, "reference_video", gjson.GetBytes(raw, "input.media.0.type").String())
			_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"PENDING"}}`, vendorID)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/"+vendorID:
			_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"SUCCEEDED","last_frame_url":"https://example.com/last.jpg?Signature=hidden","video_url":"http://mock-upstream.internal/out.mp4"},"usage":{"duration":9.45,"input_video_duration":3.2,"SR":480}}`, vendorID)
		case r.Method == http.MethodGet && r.URL.Path == "/ref.mp4":
			http.ServeContent(w, r, "ref.mp4", time.Unix(0, 0), bytes.NewReader(ref))
		case r.Method == http.MethodGet && r.URL.Path == "/out.mp4":
			outputProbes++
			http.ServeContent(w, r, "out.mp4", time.Unix(0, 0), bytes.NewReader(out))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	system_setting.GetFetchSetting().AllowPrivateIp = true
	user, token, ch := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "default", base, "test-key")
	ch.Models = alias
	ch.ModelMapping = common.GetPointer(`{"bgwhcm-happywan-prime-480p":"happywan-prime"}`)
	ch.ParamOverride = common.GetPointer(`{"operations":[{"path":"parameters.duration","mode":"set","value":-1}]}`)
	ch.CostDiscount = "0.6"
	require.NoError(t, ch.Update())
	body := fmt.Sprintf(`{"model":%q,"input":{"prompt":"Keep the motion of the reference","media":[{"type":"reference_video","url":"https://media.example.com/ref.mp4"}]},"parameters":{"duration":5,"resolution":"480P","return_last_frame":true,"watermark":false}}`, alias)
	rec := submitVideoTask(t, "/v1/video/generations", body, user, token, ch, alias)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	jobID := gjson.GetBytes(rec.Body.Bytes(), "id").String()
	require.NotEmpty(t, jobID)
	assert.NotContains(t, rec.Body.String(), vendorID)
	assert.Equal(t, alias, gjson.GetBytes(rec.Body.Bytes(), "model").String())

	var saved model.Task
	require.NoError(t, db.Where("task_id = ?", jobID).First(&saved).Error)
	assert.Equal(t, 2_314_000, saved.Quota) // 45s output and 3.2s input.
	require.NotNil(t, saved.PrivateData.BillingContext.VideoBilling)
	rate := saved.PrivateData.BillingContext.VideoBilling.Rates["480P"]
	assert.Equal(t, currency, rate.Currency)
	assert.InDelta(t, 0.10, saved.PrivateData.BillingContext.ModelPrice, 1e-12)
	if currency == "CNY" {
		assert.Equal(t, 7.0, rate.CNYPerUSD)
	}
	operation_setting.USDExchangeRate = 8
	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.First(&saved, saved.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), saved.Status)
	require.NotNil(t, saved.PrivateData.BillingContext.VideoBilling)
	assert.Equal(t, "settled", saved.PrivateData.BillingContext.VideoBilling.SettlementStatus)
	assert.Equal(t, 1, outputProbes)
	assert.EqualValues(t, 24, gjson.GetBytes(saved.Data, "fps").Int())
	assert.Equal(t, "16:9", gjson.GetBytes(saved.Data, "ratio").String())
	assert.Equal(t, "https://example.com/last.jpg?Signature=hidden", gjson.GetBytes(saved.Data, "last_frame_url").String())
	entries, err := model.ListTaskPollHistory(context.Background(), jobID, 0, 10)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	assert.NotContains(t, string(entries[0].Response), "hidden")
	assert.Equal(t, 376_500, saved.Quota) // 6.25s output and 3.2s input.
	var balance model.User
	var remaining model.Token
	require.NoError(t, db.First(&balance, user.Id).Error)
	require.NoError(t, db.First(&remaining, token.Id).Error)
	assert.Equal(t, 5_000_000-376_500, balance.Quota)
	assert.Equal(t, balance.Quota, remaining.RemainQuota)
	var costQuota int64
	require.NoError(t, db.Model(&model.CostAccountingSnapshot{}).
		Where("channel_id = ?", ch.Id).Select("SUM(cost_quota)").Scan(&costQuota).Error)
	assert.EqualValues(t, 225_900, costQuota) // The 0.6 discount applies to both components.
}

func TestBGWHCMHappyWanWatermarkedVideo(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	bs.BillingMode = map[string]string{"happywan": billing_setting.BillingModeVideoPerSecond}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{"happywan": {Resolutions: map[string]billing_setting.VideoPerSecondRate{"480P": {OutputPricePerSecond: 0.1}}}}
	clip := testmedia.ConstantRateMP4(2042, 854, 480, 49, 24)
	const frame = "https://media.example.com/frame.jpg?Signature=private"
	var posts, polls, probes int
	base := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			posts++
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "enable", r.Header.Get("X-DashScope-Async"))
			assert.JSONEq(t, `{"model":"happywan","input":{"prompt":"boat"},"parameters":{"audio":false,"ratio":"16:9","duration":2,"resolution":"480P","watermark":true,"return_last_frame":true}}`, string(raw))
			_, _ = io.WriteString(w, `{"output":{"task_id":"vendor-0001","task_status":"PENDING"}}`)
		case "/api/v1/tasks/vendor-0001":
			polls++
			_, _ = fmt.Fprintf(w, `{"output":{"task_id":"vendor-0001","task_status":"SUCCEEDED","video_url":"http://mock-upstream.internal/boat.mp4","last_frame_url":%q},"usage":{"fps":24,"ratio":"16:9","SR":480,"output_video_duration":2}}`, frame)
		case "/boat.mp4":
			probes++
			http.ServeContent(w, r, "boat.mp4", time.Unix(0, 0), bytes.NewReader(clip))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	system_setting.GetFetchSetting().AllowPrivateIp = true
	user, token, ch := seedBGWHCMTestEntities(t, db, 5000000, 5000000, "default", base, "test-key")
	rec := submitVideoTask(t, "/v1/video/generations", `{"model":"happywan","prompt":"boat","parameters":{"resolution":"480P","duration":2,"ratio":"16:9","audio":false,"watermark":true,"return_last_frame":true}}`, user, token, ch, "happywan")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	publicID := gjson.GetBytes(rec.Body.Bytes(), "id").String()
	require.NotEmpty(t, publicID)
	// Client reads may see a terminal response before the worker. They must
	// neither settle it nor trigger another upstream fetch on every read.
	var saved model.Task
	for _, live := range []bool{true, false} {
		if !live {
			service.RunTaskPollingOnce(context.Background(), nil)
		}
		for path, prefix := range map[string]string{"/v1/video/generations/": "data.", "/v1/videos/": "metadata."} {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodGet, path+publicID, nil)
			c.Params = gin.Params{{Key: "task_id", Value: publicID}}
			c.Set("id", user.Id)
			c.Set("relay_mode", relayconstant.RelayModeVideoFetchByID)
			RelayTaskFetch(c)
			require.Equal(t, 200, response.Code)
			data := response.Body.Bytes()
			assert.NotContains(t, string(data), "vendor-0001")
			assert.Equal(t, frame, gjson.GetBytes(data, prefix+"last_frame_url").String())
			assert.EqualValues(t, 24, gjson.GetBytes(data, prefix+"usage.fps").Int())
			assert.Equal(t, "16:9", gjson.GetBytes(data, prefix+"usage.ratio").String())
			assert.EqualValues(t, 2, gjson.GetBytes(data, prefix+"usage.output_video_duration").Int())
		}
		require.NoError(t, db.Where("task_id = ?", publicID).First(&saved).Error)
		if live {
			assert.Equal(t, model.TaskStatus(model.TaskStatusQueued), saved.Status)
		} else {
			assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), saved.Status)
			assert.Equal(t, "settled", saved.PrivateData.BillingContext.VideoBilling.SettlementStatus)
		}
	}
	assert.Equal(t, 1, posts)
	assert.Equal(t, 1, polls)
	assert.Zero(t, probes)
	assert.Equal(t, 100000, saved.Quota)
}

func TestHappyWanDashScopeAndPortalRefundIsolation(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	bs.BillingMode = map[string]string{"happywan": billing_setting.BillingModeVideoPerSecond}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{"happywan": {Resolutions: map[string]billing_setting.VideoPerSecondRate{"480P": {OutputPricePerSecond: 0.1}}}}
	vendorID := "hw-" + common.GetUUID()
	var polls int
	base := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"PENDING"}}`, vendorID)
		case "/api/v1/tasks/" + vendorID:
			polls++
			switch polls {
			case 1:
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
			case 2:
				_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"UNKNOWN"}}`, vendorID)
			default:
				_, _ = fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"FAILED","message":"generation failed"}}`, vendorID)
			}
		case "/api/portal/jobs/task_old_portal":
			_, _ = io.WriteString(w, `{"id":"task_old_portal","tasks":[{"status":"failed","message":"legacy failure"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	const initial = 5000000
	user, token, ch := seedBGWHCMTestEntities(t, db, initial, initial, "default", base, "fixture-key")
	rec := submitVideoTask(t, "/v1/videos", `{"model":"happywan","prompt":"boat","duration":2}`, user, token, ch, "happywan")
	require.Equal(t, 200, rec.Code)
	id := gjson.GetBytes(rec.Body.Bytes(), "id").String()
	// A second pass during Retry-After must neither query nor refund.
	for i, want := range []model.TaskStatus{model.TaskStatusQueued, model.TaskStatusQueued, model.TaskStatusQueued, model.TaskStatusFailure} {
		if i == 2 {
			time.Sleep(time.Second) // resume after the mock provider's Retry-After
		}
		service.RunTaskPollingOnce(context.Background(), nil)
		require.Equal(t, []int{1, 1, 2, 3}[i], polls)
		var row model.Task
		require.NoError(t, db.Where("task_id = ?", id).First(&row).Error)
		require.Equal(t, want, row.Status)
		if want == model.TaskStatusQueued {
			assert.Equal(t, 100000, row.Quota)
		} else {
			assert.Zero(t, row.Quota)
		}
	}
	legacy := model.Task{TaskID: "task_old_portal", Platform: "62", UserId: user.Id, ChannelId: ch.Id, Status: model.TaskStatusQueued, SubmitTime: time.Now().Unix(), Properties: model.Properties{UpstreamModelName: "happywan"}}
	require.NoError(t, db.Create(&legacy).Error)
	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.First(&legacy, legacy.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), legacy.Status)
	assert.Equal(t, "legacy failure", legacy.FailReason)
	var refunds int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
	assert.EqualValues(t, 1, refunds)
	var balance model.User
	require.NoError(t, db.First(&balance, user.Id).Error)
	assert.Equal(t, initial, balance.Quota)
}
