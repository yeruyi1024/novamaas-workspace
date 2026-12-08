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
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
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
	// Pre-consume: 30s * $0.10 + (3.20 + 4.35)s * $0.04 = $3.302 = 1,651,000
	assert.Equal(t, 1_651_000, taskHW.Quota)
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
