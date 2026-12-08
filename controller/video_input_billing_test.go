package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/abema/go-mp4"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type memPipeListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newMemPipeListener() *memPipeListener {
	return &memPipeListener{
		ch:     make(chan net.Conn, 16),
		closed: make(chan struct{}),
	}
}

func (l *memPipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *memPipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *memPipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80} }

func (l *memPipeListener) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	clientConn, serverConn := net.Pipe()
	select {
	case l.ch <- serverConn:
		return clientConn, nil
	case <-l.closed:
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, ctx.Err()
	}
}

func startInMemoryHTTPServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	listener := newMemPipeListener()
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(listener) }()

	origDefault := http.DefaultTransport
	baseTransport := origDefault.(*http.Transport).Clone()
	baseTransport.DialContext = listener.DialContext
	baseTransport.Proxy = nil
	http.DefaultTransport = baseTransport
	service.InitHttpClient()

	t.Cleanup(func() {
		_ = srv.Close()
		_ = listener.Close()
		http.DefaultTransport = origDefault
		service.InitHttpClient()
	})
	return "http://mock-upstream.internal"
}

type ctrlMemWriteSeeker struct {
	buf []byte
	pos int64
}

func (m *ctrlMemWriteSeeker) Write(p []byte) (int, error) {
	end := m.pos + int64(len(p))
	if end > int64(len(m.buf)) {
		grown := make([]byte, end)
		copy(grown, m.buf)
		m.buf = grown
	}
	copy(m.buf[m.pos:], p)
	m.pos = end
	return len(p), nil
}

func (m *ctrlMemWriteSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		m.pos = offset
	case io.SeekCurrent:
		m.pos += offset
	case io.SeekEnd:
		m.pos = int64(len(m.buf)) + offset
	}
	return m.pos, nil
}

func buildControllerTestMP4(t *testing.T, timescale, duration uint32, width, height uint16) []byte {
	t.Helper()
	var buf ctrlMemWriteSeeker
	w := mp4.NewWriter(&buf)
	writeBox := func(boxType mp4.BoxType, payload mp4.IBox) {
		_, err := w.StartBox(&mp4.BoxInfo{Type: boxType})
		require.NoError(t, err)
		if payload != nil {
			_, err = mp4.Marshal(w, payload, mp4.Context{})
			require.NoError(t, err)
		}
		_, err = w.EndBox()
		require.NoError(t, err)
	}
	writeBox(mp4.BoxTypeFtyp(), &mp4.Ftyp{MajorBrand: [4]byte{'i', 's', 'o', 'm'}, MinorVersion: 512})
	_, err := w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeMoov()})
	require.NoError(t, err)
	writeBox(mp4.BoxTypeMvhd(), &mp4.Mvhd{
		Timescale:   timescale,
		DurationV0:  duration,
		Rate:        0x00010000,
		Volume:      0x0100,
		Matrix:      [9]int32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000},
		NextTrackID: 2,
	})
	_, err = w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeTrak()})
	require.NoError(t, err)
	writeBox(mp4.BoxTypeTkhd(), &mp4.Tkhd{
		TrackID:    1,
		DurationV0: duration,
		Matrix:     [9]int32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000},
		Width:      uint32(width) << 16,
		Height:     uint32(height) << 16,
	})
	_, err = w.EndBox()
	require.NoError(t, err)
	_, err = w.EndBox()
	require.NoError(t, err)
	return buf.buf
}

func setupVideoInputBillingControllerEnv(t *testing.T) {
	t.Helper()
	bs := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	prevModes := bs.BillingMode
	prevVideo := bs.VideoPricing
	prevQuotaPerUnit := common.QuotaPerUnit

	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		bs.BillingMode = prevModes
		bs.VideoPricing = prevVideo
		common.QuotaPerUnit = prevQuotaPerUnit
		model.InvalidatePricingCache()
	})
}

func postTaskSubmission(
	t *testing.T,
	path string,
	body string,
	user *model.User,
	token *model.Token,
	channel *model.Channel,
	originModel string,
	platform constant.TaskPlatform,
) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	t.Cleanup(func() { common.CleanupBodyStorage(c) })

	c.Set("id", user.Id)
	c.Set("token_id", token.Id)
	c.Set("token_key", token.Key)
	c.Set("token_name", token.Name)
	c.Set("token_unlimited_quota", token.UnlimitedQuota)
	c.Set("group", user.Group)
	c.Set("token_group", token.Group)
	c.Set("using_group", user.Group)
	c.Set("original_model", originModel)
	c.Set("model", originModel)
	c.Set("platform", string(platform))
	c.Set(common.RequestIdKey, "req-"+common.GetUUID())
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, channel, originModel))

	RelayTask(c)
	return rec
}

func TestOptionAndPricingAPIForVideoPerSecond(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	setupVideoInputBillingControllerEnv(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	prevOptionMap := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = prevOptionMap })

	putOption := func(key, value string) (int, map[string]any) {
		payload, _ := common.Marshal(map[string]any{"key": key, "value": value})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(payload))
		c.Request.Header.Set("Content-Type", "application/json")
		UpdateOption(c)
		var out map[string]any
		_ = common.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Reject negative rate
	_, badResp := putOption(billing_setting.VideoPricingOptionKey, `{"happywan":{"resolutions":{"720P":{"output_price_per_second":-0.1,"input_video_price_per_second":0.02}}}}`)
	assert.Equal(t, false, badResp["success"])

	// Save valid video_per_second mode and pricing
	_, okMode := putOption(billing_setting.BillingModeOptionKey, `{"happywan":"video_per_second"}`)
	assert.Equal(t, true, okMode["success"])
	_, okPrice := putOption(billing_setting.VideoPricingOptionKey, `{"happywan":{"resolutions":{"480P":{"output_price_per_second":0.05,"input_video_price_per_second":0.02},"720P":{"output_price_per_second":0.1,"input_video_price_per_second":0.04},"1080P":{"output_price_per_second":0.2,"input_video_price_per_second":0.08}}}}`)
	assert.Equal(t, true, okPrice["success"])

	// Recognized by HasModelBillingConfig without legacy ModelPrice/ModelRatio
	assert.True(t, relayhelper.HasModelBillingConfig("happywan"))

	// Seed an ability so model appears in /api/pricing
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "happywan",
		ChannelId: 1,
		Enabled:   true,
	}).Error)
	model.InvalidatePricingCache()

	pricings := model.GetPricing()
	var found *model.Pricing
	for i := range pricings {
		if pricings[i].ModelName == "happywan" {
			found = &pricings[i]
			break
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, billing_setting.BillingModeVideoPerSecond, found.BillingMode)
	require.NotNil(t, found.VideoPricing)
	assert.InDelta(t, 0.10, found.VideoPricing.Resolutions["720P"].OutputPricePerSecond, 1e-6)
	assert.InDelta(t, 0.04, found.VideoPricing.Resolutions["720P"].InputVideoPricePerSecond, 1e-6)
}

func TestVideoInputBillingEndToEnd_AliAndBGWHCM(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	setupVideoInputBillingControllerEnv(t)
	ossDriver := seedBGWHCMRelayStoragePolicy(t, db, true)

	bs := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	bs.BillingMode = map[string]string{
		"happywan":          billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video":      billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video-480p": billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video-720p": billing_setting.BillingModeVideoPerSecond,
	}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		"happywan": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"480P":  {OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02},
				"720P":  {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04},
				"1080P": {OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08},
			},
		},
		"wan3.0-video": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"480P":  {OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02},
				"720P":  {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04},
				"1080P": {OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08},
			},
		},
		"wan3.0-video-480p": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"480P": {OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02},
			},
		},
		"wan3.0-video-720p": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"720P": {OutputPricePerSecond: 0.12, InputVideoPricePerSecond: 0.05},
			},
		},
	}

	// Verify legacy non-video_per_second model (wan3.0-video-1080p) stays on ModelPrice.
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"wan3.0-video-1080p": 0.8}`))

	bgwMP4 := buildControllerTestMP4(t, 1000, 7500, 1280, 720) // 7.5s @ 720P

	upstreamBaseURL := startInMemoryHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		// Ali submit
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			raw, _ := io.ReadAll(r.Body)
			if bytes.Contains(raw, []byte("camera orbits slowly")) {
				assert.Contains(t, string(raw), "https://oss-mock.example.com/")
			}
			assert.NotContains(t, string(raw), "base64,")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"request_id":"ali-req-1","output":{"task_id":"ali-upstream-1","task_status":"PENDING"}}`))
		// Ali poll
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tasks/ali-upstream-1":
			w.Header().Set("Content-Type", "application/json")
			// Vendor returns 6.25s output, 0.0 input (vendor doesn't charge input!), SR: 720
			_, _ = w.Write([]byte(`{
				"request_id": "ali-poll-1",
				"output": {"task_id": "ali-upstream-1", "task_status": "SUCCEEDED", "video_url": "http://mock-upstream.internal/ali-out.mp4"},
				"usage": {"video_count": 1, "duration": 6.25, "output_video_duration": 6.25, "input_video_duration": 0.0, "SR": 720}
			}`))
		// BGWHCM submit
		case r.Method == http.MethodPost && r.URL.Path == "/api/portal/jobs":
			var jobReq struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&jobReq)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"id":%q,"status":"queued","tasks":[{"index":0,"status":"queued"}]}`, jobReq.ID)
		// BGWHCM poll
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/portal/jobs/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/portal/jobs/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{
				"id":%q,
				"status":"completed",
				"resolution":"720P",
				"tasks":[{"index":0,"status":"completed","seconds":5.0,"gen_seconds":44.9,"download_url":"/api/portal/tasks/bgw-dl-1/download"}]
			}`, id)
		// BGWHCM authenticated download artifact
		case r.Method == http.MethodGet && r.URL.Path == "/api/portal/tasks/bgw-dl-1/download":
			if r.Header.Get("Authorization") != "Bearer bgw-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.ServeContent(w, r, "out.mp4", time.Unix(0, 0), bytes.NewReader(bgwMP4))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	system_setting.GetFetchSetting().EnableSSRFProtection = false
	system_setting.GetFetchSetting().AllowPrivateIp = true

	user := &model.User{Username: "e2e_user", Group: "default", Status: common.UserStatusEnabled, Quota: 20_000_000}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tok-e2e-video", Name: "e2e-tok", Status: common.TokenStatusEnabled, RemainQuota: 20_000_000, Group: "default"}
	require.NoError(t, db.Create(token).Error)

	aliMapping := `{"wan3.0-video-480p":"wan3.0-video"}`
	aliCh := &model.Channel{
		Type:         constant.ChannelTypeAli,
		Name:         "Ali_HappyWan",
		Key:          "ali-key",
		BaseURL:      &upstreamBaseURL,
		Models:       "happywan,wan3.0-video,wan3.0-video-480p",
		Group:        "default",
		Status:       common.ChannelStatusEnabled,
		ModelMapping: &aliMapping,
		CostDiscount: "0.6",
	}
	require.NoError(t, db.Create(aliCh).Error)

	bgwCh := &model.Channel{
		Type:         constant.ChannelTypeBGWHCM,
		Name:         "BGWHCM_Wan3",
		Key:          "bgw-key",
		BaseURL:      &upstreamBaseURL,
		Models:       "wan3.0-video-720p,wan3.0-video-1080p",
		Group:        "default",
		Status:       common.ChannelStatusEnabled,
		CostDiscount: "0.5",
	}
	require.NoError(t, db.Create(bgwCh).Error)

	// 1. Ali HappyWan WITH input reference video (4.35s) + auto duration (-1)
	inputMP4 := buildControllerTestMP4(t, 1000, 4350, 1280, 720)
	inputDataURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(inputMP4)
	aliReqBody := fmt.Sprintf(`{
		"model": "happywan",
		"input": {
			"prompt": "camera orbits slowly",
			"media": [{"type": "reference_video", "url": %q}]
		},
		"parameters": {"resolution": "720P", "duration": -1}
	}`, inputDataURI)

	rec1 := postTaskSubmission(t, "/v1/videos", aliReqBody, user, token, aliCh, "happywan", constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeAli)))
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	assert.Equal(t, 1, ossDriver.putCount)

	var aliSubmitResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(rec1.Body.Bytes(), &aliSubmitResp))
	require.NotEmpty(t, aliSubmitResp.ID)

	// Pre-consume: 30s * $0.10 + 4.35s * $0.04 = $3.174 = 1,587,000
	var task1 model.Task
	require.NoError(t, db.Where("task_id = ?", aliSubmitResp.ID).First(&task1).Error)
	assert.Equal(t, 1_587_000, task1.Quota)
	require.NotNil(t, task1.PrivateData.BillingContext)
	assert.False(t, task1.PrivateData.BillingContext.PerCallBilling)
	assert.Equal(t, "0.6", task1.PrivateData.BillingContext.CostDiscount)
	require.NotNil(t, task1.PrivateData.BillingContext.VideoBilling)
	assert.True(t, task1.PrivateData.BillingContext.VideoBilling.HasInputVideo)
	assert.InDelta(t, 4.35, task1.PrivateData.BillingContext.VideoBilling.ProbedInputVideoSeconds, 1e-6)

	// Trigger background poll -> settles to 6.25s * $0.10 + 4.35s * $0.04 = $0.799 = 399,500
	service.RunTaskPollingOnce(context.Background(), nil)

	require.NoError(t, db.First(&task1, task1.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task1.Status)
	assert.Equal(t, 399_500, task1.Quota)
	assert.Equal(t, "settled", task1.PrivateData.BillingContext.VideoBilling.SettlementStatus)
	assert.Equal(t, "probed_input_media", task1.PrivateData.BillingContext.VideoBilling.ActualInputSource)

	// 1b. Ali HappyWan WITHOUT input video -> bills output only ($0.10/s * 5s = 250,000), 0 input seconds!
	noInputBody := `{"model":"happywan","input":{"prompt":"sunlight over forest"},"parameters":{"resolution":"720P","duration":5}}`
	recNoInput := postTaskSubmission(t, "/v1/videos", noInputBody, user, token, aliCh, "happywan", constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeAli)))
	require.Equal(t, http.StatusOK, recNoInput.Code, recNoInput.Body.String())
	var noInputResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recNoInput.Body.Bytes(), &noInputResp))
	var taskNoInput model.Task
	require.NoError(t, db.Where("task_id = ?", noInputResp.ID).First(&taskNoInput).Error)
	assert.Equal(t, 250_000, taskNoInput.Quota)
	assert.False(t, taskNoInput.PrivateData.BillingContext.VideoBilling.HasInputVideo)
	assert.Equal(t, 0.0, taskNoInput.PrivateData.BillingContext.VideoBilling.PreConsumeInputSeconds)

	// 2. Ali resolution alias wan3.0-video-480p omitting resolution -> sends 720P -> MUST bill sibling 720P ($0.12/s * 5s = 300,000), NOT 480P ($0.05/s = 125,000)!
	aliasBody := `{"model":"wan3.0-video-480p","input":{"prompt":"no resolution field"}}`
	recAlias := postTaskSubmission(t, "/v1/video/generations", aliasBody, user, token, aliCh, "wan3.0-video-480p", constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeAli)))
	require.Equal(t, http.StatusOK, recAlias.Code, recAlias.Body.String())
	var aliasResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recAlias.Body.Bytes(), &aliasResp))
	var taskAlias model.Task
	require.NoError(t, db.Where("task_id = ?", aliasResp.ID).First(&taskAlias).Error)
	assert.Equal(t, "720P", taskAlias.PrivateData.BillingContext.VideoBilling.SentResolution)
	assert.Equal(t, 300_000, taskAlias.Quota, "must bill actual sent 720P rate (sibling wan3.0-video-720p), never undercharge at 480P")

	// 3. BGWHCM wan3.0-video-720p in video_per_second mode: pre-consumes 5s * $0.12 = 300,000, probes delivered 7.5s MP4 -> settles to 7.5s * $0.12 = 450,000!
	bgwBody := `{"model":"wan3.0-video-720p","input":{"prompt":"ocean waves"},"parameters":{"duration":5}}`
	recBGW := postTaskSubmission(t, "/v1/videos", bgwBody, user, token, bgwCh, "wan3.0-video-720p", constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeBGWHCM)))
	require.Equal(t, http.StatusOK, recBGW.Code, recBGW.Body.String())
	var bgwResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recBGW.Body.Bytes(), &bgwResp))
	var taskBGW model.Task
	require.NoError(t, db.Where("task_id = ?", bgwResp.ID).First(&taskBGW).Error)
	assert.Equal(t, 300_000, taskBGW.Quota)
	assert.False(t, taskBGW.PrivateData.BillingContext.PerCallBilling)

	// Poll -> probes 7.5s MP4 -> settles to 450,000 (+150,000 supplement)
	service.RunTaskPollingOnce(context.Background(), nil)

	require.NoError(t, db.First(&taskBGW, taskBGW.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), taskBGW.Status)
	assert.Equal(t, 450_000, taskBGW.Quota)
	assert.Equal(t, "settled", taskBGW.PrivateData.BillingContext.VideoBilling.SettlementStatus)
	assert.Equal(t, "probed_output_media", taskBGW.PrivateData.BillingContext.VideoBilling.OutputDurationSource)

	// 4. Legacy model wan3.0-video-1080p (not in video_per_second mode) stays on ModelPrice per-call billing!
	legacyBody := `{"model":"wan3.0-video-1080p","input":{"prompt":"legacy path"},"parameters":{"duration":5}}`
	recLegacy := postTaskSubmission(t, "/v1/videos", legacyBody, user, token, bgwCh, "wan3.0-video-1080p", constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeBGWHCM)))
	require.Equal(t, http.StatusOK, recLegacy.Code, recLegacy.Body.String())
	var legacyResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recLegacy.Body.Bytes(), &legacyResp))
	var taskLegacy model.Task
	require.NoError(t, db.Where("task_id = ?", legacyResp.ID).First(&taskLegacy).Error)
	// $0.8 * 5s * 500,000 = 2,000,000; PerCallBilling = true, VideoBilling = nil
	assert.Equal(t, 2_000_000, taskLegacy.Quota)
	assert.True(t, taskLegacy.PrivateData.BillingContext.PerCallBilling)
	assert.Nil(t, taskLegacy.PrivateData.BillingContext.VideoBilling)
}

type aliE2EMockOSSDriver struct {
	mu          sync.Mutex
	objects     map[string][]byte
	putCount    int
	failPut     bool
	failPresign bool
	presignURL  string
}

func (d *aliE2EMockOSSDriver) PutObject(_ context.Context, objectKey, _ string, _ int64, body io.Reader) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.putCount++
	if d.failPut {
		return "", errors.New("mock private oss put failed")
	}
	payload, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	d.objects[objectKey] = payload
	return fmt.Sprintf("etag-%d", d.putCount), nil
}

func (d *aliE2EMockOSSDriver) GetObject(_ context.Context, objectKey string) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	payload, ok := d.objects[objectKey]
	if !ok {
		return nil, errors.New("missing object")
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

func (d *aliE2EMockOSSDriver) PresignGet(_ context.Context, objectKey string, ttl time.Duration, _ ...storageService.ObjectGetOptions) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failPresign {
		return "", errors.New("mock private oss presign failed")
	}
	if d.presignURL != "" {
		return d.presignURL, nil
	}
	return fmt.Sprintf("https://private-oss.oss-cn-hangzhou.aliyuncs.com/%s?x-oss-credential=fixture-oss-access-id/20261208/cn-hangzhou/oss/aliyun_v4_request&x-oss-signature=deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567&x-oss-expires=%d",
		strings.TrimLeft(objectKey, "/"), int64(ttl/time.Second)), nil
}

func (d *aliE2EMockOSSDriver) DeleteObject(_ context.Context, objectKey string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.objects, objectKey)
	return nil
}

func TestAliOSSInputCompatibilityAndVideoBillingEndToEnd(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	setupVideoInputBillingControllerEnv(t)

	// Seed Ali relay_media_temp storage policy with controllable mock driver.
	profile := &model.StorageProfile{
		Name:         "ali-e2e-private-oss",
		ProviderType: model.StorageProviderAliyunOSS,
		Status:       model.StorageProfileStatusEnabled,
		Endpoint:     "https://oss-cn-hangzhou.aliyuncs.com",
		Region:       "cn-hangzhou",
		Bucket:       "private-oss",
		Config:       "{}",
	}
	require.NoError(t, db.Create(profile).Error)
	credential := &model.StorageCredential{
		StorageProfileID: profile.ID,
		AuthType:         model.StorageCredentialAuthEnvironment,
		Version:          1,
		Status:           model.StorageCredentialStatusActive,
	}
	require.NoError(t, db.Create(credential).Error)
	policy := model.DefaultRelayMediaStoragePolicy()
	policy.StorageProfileID = profile.ID
	policy.Enabled = true
	require.NoError(t, db.Create(policy).Error)

	ossDriver := &aliE2EMockOSSDriver{objects: make(map[string][]byte)}
	t.Cleanup(storageService.SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (storageService.ObjectDriver, error) {
		return ossDriver, nil
	}))

	bs := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	bs.BillingMode = map[string]string{
		"happywan":     billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video": billing_setting.BillingModeVideoPerSecond,
	}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		"happywan": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"720P": {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04},
			},
		},
		"wan3.0-video": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"720P": {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04},
			},
		},
	}

	publicRefMP4 := buildControllerTestMP4(t, 1000, 3200, 1280, 720) // 3.20s
	base64RefMP4 := buildControllerTestMP4(t, 1000, 4350, 1280, 720) // 4.35s
	base64VideoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(base64RefMP4)
	pngURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	rawMP3 := []byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02, 0x03, 0x04}
	audioMP3URI := "data:audio/mp3;base64," + base64.StdEncoding.EncodeToString(rawMP3)

	type capturedSubmit struct {
		body               []byte
		ossResourceResolve string
	}
	var (
		mu             sync.Mutex
		submitSeq      int
		submitsByID    = make(map[string]capturedSubmit)
		pollResponses  = make(map[string]string)
		submitCount    int
	)

	upstreamBaseURL := startInMemoryHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/public/ref.mp4":
			http.ServeContent(w, r, "ref.mp4", time.Unix(0, 0), bytes.NewReader(publicRefMP4))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			submitSeq++
			submitCount++
			upstreamTaskID := fmt.Sprintf("ali-oss-task-%d", submitSeq)
			submitsByID[upstreamTaskID] = capturedSubmit{
				body:               append([]byte(nil), raw...),
				ossResourceResolve: r.Header.Get("X-DashScope-OssResourceResolve"),
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"request_id":"req-%s","output":{"task_id":%q,"task_status":"PENDING"}}`, upstreamTaskID, upstreamTaskID)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
			mu.Lock()
			respBody := pollResponses[id]
			mu.Unlock()
			if respBody == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(respBody))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	system_setting.GetFetchSetting().EnableSSRFProtection = false
	system_setting.GetFetchSetting().AllowPrivateIp = true

	user := &model.User{Username: "ali_oss_user", Group: "default", Status: common.UserStatusEnabled, Quota: 50_000_000}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tok-ali-oss", Name: "ali-oss-tok", Status: common.TokenStatusEnabled, RemainQuota: 50_000_000, Group: "default"}
	require.NoError(t, db.Create(token).Error)

	aliCh := &model.Channel{
		Type:     constant.ChannelTypeAli,
		Name:     "Ali_Official_Primary",
		Key:      "ali-key-1",
		BaseURL:  &upstreamBaseURL,
		Models:   "happywan,wan3.0-video",
		Group:    "default",
		Status:   common.ChannelStatusEnabled,
		Priority: common.GetPointer(int64(10)),
		Weight:   common.GetPointer(uint(10)),
	}
	require.NoError(t, db.Create(aliCh).Error)
	aliBackupCh := &model.Channel{
		Type:     constant.ChannelTypeAli,
		Name:     "Ali_Official_Backup",
		Key:      "ali-key-2",
		BaseURL:  &upstreamBaseURL,
		Models:   "happywan,wan3.0-video",
		Group:    "default",
		Status:   common.ChannelStatusEnabled,
		Priority: common.GetPointer(int64(5)),
		Weight:   common.GetPointer(uint(10)),
	}
	require.NoError(t, db.Create(aliBackupCh).Error)
	for _, ch := range []*model.Channel{aliCh, aliBackupCh} {
		for _, m := range []string{"happywan", "wan3.0-video"} {
			require.NoError(t, db.Create(&model.Ability{
				Group:     "default",
				Model:     m,
				ChannelId: ch.Id,
				Enabled:   true,
				Priority:  ch.Priority,
				Weight:    10,
			}).Error)
		}
	}

	aliPlatform := constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeAli))
	publicVideoURL := upstreamBaseURL + "/public/ref.mp4?token=client-public-token"
	ossInstantURI := "oss://dashscope-instant/2026-12-08/vendor-uploaded.mp4"

	// 1. Public HTTP(S) reference video with OSS disabled -> passes through without OSS upload, probes & settles accurately.
	require.NoError(t, db.Model(policy).Update("enabled", false).Error)
	recPub := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "happywan",
		"input": {"prompt": "public only", "media": [{"type": "reference_video", "url": %q}]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, publicVideoURL), user, token, aliCh, "happywan", aliPlatform)
	require.Equal(t, http.StatusOK, recPub.Code, recPub.Body.String())
	assert.Equal(t, 0, ossDriver.putCount, "public URL must never upload to OSS")

	var pubResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recPub.Body.Bytes(), &pubResp))
	var taskPub model.Task
	require.NoError(t, db.Where("task_id = ?", pubResp.ID).First(&taskPub).Error)
	// Pre-consume: 5s * $0.10 + 3.20s * $0.04 = $0.628 = 314,000
	assert.Equal(t, 314_000, taskPub.Quota)
	subPub := submitsByID[taskPub.PrivateData.UpstreamTaskID]
	assert.Equal(t, publicVideoURL, gjson.GetBytes(subPub.body, "input.media.0.url").String())
	assert.Empty(t, subPub.ossResourceResolve)

	// Verify persisted upstream snapshot masks client-public-token while outbound retained it.
	snapPub, foundPub, err := model.GetArchivedRequestSnapshots(taskPub.TaskID, "")
	require.NoError(t, err)
	require.True(t, foundPub)
	require.NotEmpty(t, snapPub.Upstream)
	assert.NotContains(t, string(snapPub.Upstream), "client-public-token")

	// 2. Existing oss://dashscope-instant/... with OSS disabled -> sent verbatim WITH X-DashScope-OssResourceResolve: enable.
	recOSS := postTaskSubmission(t, "/v1/video/generations", fmt.Sprintf(`{
		"model": "wan3.0-video",
		"input": {"prompt": "oss only", "media": [{"type": "reference_video", "url": %q}]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, ossInstantURI), user, token, aliCh, "wan3.0-video", aliPlatform)
	require.Equal(t, http.StatusOK, recOSS.Code, recOSS.Body.String())
	assert.Equal(t, 0, ossDriver.putCount, "existing oss://dashscope-instant URI must never upload to OSS")

	var ossResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recOSS.Body.Bytes(), &ossResp))
	var taskOSS model.Task
	require.NoError(t, db.Where("task_id = ?", ossResp.ID).First(&taskOSS).Error)
	// Pre-consume: 5s * $0.10 + 30s (conservative OSS reserve) * $0.04 = $1.70 = 850,000
	assert.Equal(t, 850_000, taskOSS.Quota)
	subOSS := submitsByID[taskOSS.PrivateData.UpstreamTaskID]
	assert.Equal(t, ossInstantURI, gjson.GetBytes(subOSS.body, "input.media.0.url").String())
	assert.Equal(t, "enable", subOSS.ossResourceResolve)

	// Complete taskOSS with Bailian returning actual input_video_duration = 6.50s, output = 5.0s -> $0.76 = 380,000
	mu.Lock()
	pollResponses[taskPub.PrivateData.UpstreamTaskID] = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream/out1.mp4"},"usage":{"duration":5.0,"output_video_duration":5.0,"input_video_duration":0.0,"SR":720}}`, taskPub.PrivateData.UpstreamTaskID)
	pollResponses[taskOSS.PrivateData.UpstreamTaskID] = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream/out2.mp4"},"usage":{"duration":5.0,"output_video_duration":5.0,"input_video_duration":6.5,"SR":720}}`, taskOSS.PrivateData.UpstreamTaskID)
	mu.Unlock()
	service.RunTaskPollingOnce(context.Background(), nil)

	require.NoError(t, db.First(&taskPub, taskPub.ID).Error)
	assert.Equal(t, 314_000, taskPub.Quota)
	assert.Equal(t, "probed_input_media", taskPub.PrivateData.BillingContext.VideoBilling.ActualInputSource)
	require.NoError(t, db.First(&taskOSS, taskOSS.ID).Error)
	assert.Equal(t, 380_000, taskOSS.Quota)
	assert.Equal(t, "upstream_usage", taskOSS.PrivateData.BillingContext.VideoBilling.ActualInputSource)

	// 3. Re-enable OSS: Mixed public HTTPS video (3.20s) + Base64 video (4.35s) + image Base64 + audio MP3 Base64
	require.NoError(t, db.Model(policy).Update("enabled", true).Error)

	// 3a. HappyWan: ONLY Base64 video uploaded (putCount +1); public HTTPS video, image Base64, and audio Base64 pass through!
	recMixHW := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "happywan",
		"input": {"prompt": "mixed happywan", "media": [
			{"type": "reference_image", "url": %q},
			{"type": "reference_video", "url": %q},
			{"type": "reference_video", "url": %q},
			{"type": "reference_audio", "url": %q}
		]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, pngURI, publicVideoURL, base64VideoURI, audioMP3URI), user, token, aliCh, "happywan", aliPlatform)
	require.Equal(t, http.StatusOK, recMixHW.Code, recMixHW.Body.String())
	assert.Equal(t, 1, ossDriver.putCount, "HappyWan must upload only data:video, not public video, image, or native audio")

	var mixHWResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recMixHW.Body.Bytes(), &mixHWResp))
	var taskMixHW model.Task
	require.NoError(t, db.Where("task_id = ?", mixHWResp.ID).First(&taskMixHW).Error)
	// Probed sum = 3.20 + 4.35 = 7.55s; Pre-consume = 5*$0.10 + 7.55*$0.04 = $0.802 = 401,000
	assert.Equal(t, 401_000, taskMixHW.Quota)
	assert.InDelta(t, 7.55, taskMixHW.PrivateData.BillingContext.VideoBilling.ProbedInputVideoSeconds, 1e-6)

	subMixHW := submitsByID[taskMixHW.PrivateData.UpstreamTaskID]
	assert.Equal(t, pngURI, gjson.GetBytes(subMixHW.body, "input.media.0.url").String())
	assert.Equal(t, publicVideoURL, gjson.GetBytes(subMixHW.body, "input.media.1.url").String())
	hwStagedURL := gjson.GetBytes(subMixHW.body, "input.media.2.url").String()
	assert.NoError(t, storageService.ValidateSignedHTTPSURL(hwStagedURL))
	assert.Contains(t, hwStagedURL, "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567")
	assert.Equal(t, audioMP3URI, gjson.GetBytes(subMixHW.body, "input.media.3.url").String())
	assert.Empty(t, subMixHW.ossResourceResolve)

	snapMixHW, foundMixHW, err := model.GetArchivedRequestSnapshots(taskMixHW.TaskID, "")
	require.NoError(t, err)
	require.True(t, foundMixHW)
	require.NotEmpty(t, snapMixHW.Upstream)
	assert.NotContains(t, string(snapMixHW.Upstream), "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567")
	assert.NotContains(t, string(snapMixHW.Upstream), "fixture-oss-access-id")
	assert.Contains(t, string(snapMixHW.Upstream), "https://private-oss.oss-cn-hangzhou.aliyuncs.com/")

	// 3b. Wan 3.0: BOTH Base64 video AND Base64 audio uploaded (putCount +2 -> total 3); public HTTPS video & image Base64 pass through!
	recMixW3 := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "wan3.0-video",
		"input": {"prompt": "mixed wan3", "media": [
			{"type": "first_frame", "url": %q},
			{"type": "reference_video", "url": %q},
			{"type": "reference_video", "url": %q},
			{"type": "reference_audio", "url": %q}
		]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, pngURI, publicVideoURL, base64VideoURI, audioMP3URI), user, token, aliCh, "wan3.0-video", aliPlatform)
	require.Equal(t, http.StatusOK, recMixW3.Code, recMixW3.Body.String())
	assert.Equal(t, 3, ossDriver.putCount, "Wan 3.0 must upload data:video and data:audio, not public video or image")

	var mixW3Resp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recMixW3.Body.Bytes(), &mixW3Resp))
	var taskMixW3 model.Task
	require.NoError(t, db.Where("task_id = ?", mixW3Resp.ID).First(&taskMixW3).Error)
	assert.Equal(t, 401_000, taskMixW3.Quota)
	subMixW3 := submitsByID[taskMixW3.PrivateData.UpstreamTaskID]
	assert.Equal(t, pngURI, gjson.GetBytes(subMixW3.body, "input.media.0.url").String())
	assert.Equal(t, publicVideoURL, gjson.GetBytes(subMixW3.body, "input.media.1.url").String())
	assert.NoError(t, storageService.ValidateSignedHTTPSURL(gjson.GetBytes(subMixW3.body, "input.media.2.url").String()))
	assert.NoError(t, storageService.ValidateSignedHTTPSURL(gjson.GetBytes(subMixW3.body, "input.media.3.url").String()))

	snapMixW3, foundMixW3, err := model.GetArchivedRequestSnapshots(taskMixW3.TaskID, "")
	require.NoError(t, err)
	require.True(t, foundMixW3)
	require.NotEmpty(t, snapMixW3.Upstream)
	assert.NotContains(t, string(snapMixW3.Upstream), "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567")
	assert.NotContains(t, string(snapMixW3.Upstream), "fixture-oss-access-id")
	assert.Contains(t, string(snapMixW3.Upstream), "https://private-oss.oss-cn-hangzhou.aliyuncs.com/")

	// 4. Mixed oss://dashscope-instant/... + Base64 video (4.35s) -> only Base64 uploaded (+1 -> total 4), OssResourceResolve: enable, pre-consume 34.35s input.
	recMixOSS := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "happywan",
		"input": {"prompt": "mixed oss and base64", "media": [
			{"type": "reference_video", "url": %q},
			{"type": "reference_video", "url": %q}
		]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, ossInstantURI, base64VideoURI), user, token, aliCh, "happywan", aliPlatform)
	require.Equal(t, http.StatusOK, recMixOSS.Code, recMixOSS.Body.String())
	assert.Equal(t, 4, ossDriver.putCount)

	var mixOSSResp struct {
		ID string `json:"id"`
	}
	require.NoError(t, common.Unmarshal(recMixOSS.Body.Bytes(), &mixOSSResp))
	var taskMixOSS model.Task
	require.NoError(t, db.Where("task_id = ?", mixOSSResp.ID).First(&taskMixOSS).Error)
	// Pre-consume: 5*$0.10 + (30 + 4.35)*$0.04 = $1.874 = 937,000
	assert.Equal(t, 937_000, taskMixOSS.Quota)
	subMixOSS := submitsByID[taskMixOSS.PrivateData.UpstreamTaskID]
	assert.Equal(t, ossInstantURI, gjson.GetBytes(subMixOSS.body, "input.media.0.url").String())
	assert.NoError(t, storageService.ValidateSignedHTTPSURL(gjson.GetBytes(subMixOSS.body, "input.media.1.url").String()))
	assert.Equal(t, "enable", subMixOSS.ossResourceResolve)

	// Settle mixed tasks: HappyWan vendor reports 0 input (falls back to probed 7.55s); Wan3 reports 7.55s; Mixed OSS+Base64 reports 8.85s.
	mu.Lock()
	pollResponses[taskMixHW.PrivateData.UpstreamTaskID] = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream/out3.mp4"},"usage":{"duration":6.0,"output_video_duration":6.0,"input_video_duration":0.0,"SR":720}}`, taskMixHW.PrivateData.UpstreamTaskID)
	pollResponses[taskMixW3.PrivateData.UpstreamTaskID] = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream/out4.mp4"},"usage":{"duration":5.0,"output_video_duration":5.0,"input_video_duration":7.55,"SR":720}}`, taskMixW3.PrivateData.UpstreamTaskID)
	pollResponses[taskMixOSS.PrivateData.UpstreamTaskID] = fmt.Sprintf(`{"output":{"task_id":%q,"task_status":"SUCCEEDED","video_url":"http://mock-upstream/out5.mp4"},"usage":{"duration":5.0,"output_video_duration":5.0,"input_video_duration":8.85,"SR":720}}`, taskMixOSS.PrivateData.UpstreamTaskID)
	mu.Unlock()
	service.RunTaskPollingOnce(context.Background(), nil)

	require.NoError(t, db.First(&taskMixHW, taskMixHW.ID).Error)
	// 6.0*$0.10 + 7.55*$0.04 = $0.902 = 451,000
	assert.Equal(t, 451_000, taskMixHW.Quota)
	assert.Equal(t, "probed_input_media", taskMixHW.PrivateData.BillingContext.VideoBilling.ActualInputSource)

	require.NoError(t, db.First(&taskMixW3, taskMixW3.ID).Error)
	assert.Equal(t, 401_000, taskMixW3.Quota)
	assert.Equal(t, "upstream_usage", taskMixW3.PrivateData.BillingContext.VideoBilling.ActualInputSource)

	require.NoError(t, db.First(&taskMixOSS, taskMixOSS.ID).Error)
	// 5.0*$0.10 + 8.85*$0.04 = $0.854 = 427,000 (refunded excess from 937,000)
	assert.Equal(t, 427_000, taskMixOSS.Quota)
	assert.Equal(t, "upstream_usage", taskMixOSS.PrivateData.BillingContext.VideoBilling.ActualInputSource)

	// 5. OSS disabled (503) and OSS upload failure (502) with RetryTimes=2: fail fast, no upstream call, no failover retry, full pre-consume refund.
	common.RetryTimes = 2
	beforeSubmits := submitCount

	// 5a. OSS disabled
	require.NoError(t, db.Model(policy).Update("enabled", false).Error)
	require.NoError(t, db.First(user, user.Id).Error)
	require.NoError(t, db.First(token, token.Id).Error)
	quotaBeforeDisabled := user.Quota
	tokenQuotaBeforeDisabled := token.RemainQuota

	recOff := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "happywan",
		"input": {"prompt": "oss disabled", "media": [{"type": "reference_video", "url": %q}]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, base64VideoURI), user, token, aliCh, "happywan", aliPlatform)
	assert.Equal(t, http.StatusServiceUnavailable, recOff.Code, recOff.Body.String())
	assert.Equal(t, "base64_staging_unavailable", gjson.GetBytes(recOff.Body.Bytes(), "code").String())
	assert.Equal(t, beforeSubmits, submitCount, "must never call upstream when OSS is disabled")
	require.Eventually(t, func() bool {
		var u model.User
		var tk model.Token
		return db.First(&u, user.Id).Error == nil &&
			db.First(&tk, token.Id).Error == nil &&
			u.Quota == quotaBeforeDisabled &&
			tk.RemainQuota == tokenQuotaBeforeDisabled
	}, 2*time.Second, 10*time.Millisecond, "user and token quota must be fully refunded when OSS is disabled")

	// 5b. OSS upload failure
	require.NoError(t, db.Model(policy).Update("enabled", true).Error)
	ossDriver.failPut = true
	putsBeforeFail := ossDriver.putCount
	recFail := postTaskSubmission(t, "/v1/videos", fmt.Sprintf(`{
		"model": "happywan",
		"input": {"prompt": "oss upload fail", "media": [{"type": "reference_video", "url": %q}]},
		"parameters": {"resolution": "720P", "duration": 5}
	}`, base64VideoURI), user, token, aliCh, "happywan", aliPlatform)
	assert.Equal(t, http.StatusBadGateway, recFail.Code, recFail.Body.String())
	assert.Equal(t, "base64_staging_failed", gjson.GetBytes(recFail.Body.Bytes(), "code").String())
	assert.Equal(t, beforeSubmits, submitCount, "must never call upstream when OSS upload fails")
	assert.Equal(t, putsBeforeFail+1, ossDriver.putCount, "must not retry OSS upload across channels on staging failure")
	require.Eventually(t, func() bool {
		var u model.User
		var tk model.Token
		return db.First(&u, user.Id).Error == nil &&
			db.First(&tk, token.Id).Error == nil &&
			u.Quota == quotaBeforeDisabled &&
			tk.RemainQuota == tokenQuotaBeforeDisabled
	}, 2*time.Second, 10*time.Millisecond, "user and token quota must be fully refunded when OSS upload fails")
}
