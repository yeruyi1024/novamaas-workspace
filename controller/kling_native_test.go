package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	taskkling "github.com/QuantumNous/new-api/relay/channel/task/kling"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func setupKlingIntegrationRouter(t *testing.T, user *model.User, token *model.Token) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()

	authInject := func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("username", user.Username)
		c.Set("role", user.Role)
		c.Set("group", user.Group)
		common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, token.Group)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
		common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
		common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
		c.Set("token_name", token.Name)
		c.Set("token_quota", token.RemainQuota)
		c.Set("token_unlimited_quota", token.UnlimitedQuota)
		c.Set("user_quota", user.Quota)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "")
		common.SetContextKey(c, common.RequestIdKey, "req-"+common.GetUUID())
		c.Next()
	}

	v1 := engine.Group("/v1", authInject)
	{
		v1.POST("/videos", middleware.Distribute(), RelayTask)
		v1.POST("/video/generations", middleware.Distribute(), RelayTask)
		v1.GET("/videos/:task_id", middleware.Distribute(), RelayTaskFetch)
		v1.GET("/video/generations/:task_id", middleware.Distribute(), RelayTaskFetch)
	}

	klingV1 := engine.Group("/kling/v1", middleware.KlingRequestConvert(), authInject, middleware.Distribute())
	{
		klingV1.POST("/videos/text2video", RelayTask)
		klingV1.POST("/videos/image2video", RelayTask)
		klingV1.GET("/videos/text2video/:task_id", RelayTaskFetch)
	}

	for _, prefix := range []string{"", "/kling"} {
		g := engine.Group(prefix, authInject)
		{
			g.POST("/text-to-video/:model", middleware.Distribute(), RelayTask)
			g.POST("/image-to-video/:model", middleware.Distribute(), RelayTask)
			g.POST("/omni-video/:model", middleware.Distribute(), RelayTask)
			g.GET("/tasks", RelayKlingTaskFetch)
		}
	}
	return engine
}

func extractJWTIssuer(t *testing.T, authHeader, secret string) string {
	t.Helper()
	require.True(t, strings.HasPrefix(authHeader, "Bearer "), authHeader)
	tok, err := jwt.Parse(strings.TrimPrefix(authHeader, "Bearer "), func(token *jwt.Token) (any, error) {
		return []byte(secret), nil
	})
	require.NoError(t, err)
	require.True(t, tok.Valid)
	iss, _ := tok.Claims.(jwt.MapClaims)["iss"].(string)
	return iss
}

func TestKling4EndToEndSubmitPollSettleAndQuery(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	bs.BillingMode = map[string]string{
		"kling-4.0": billing_setting.BillingModeVideoPerSecond,
		"my-kling4": billing_setting.BillingModeVideoPerSecond,
	}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		"kling-4.0": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"720P":  {OutputPricePerSecond: 0.14, InputVideoPricePerSecond: 0.08},
				"1080P": {OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.12},
			},
		},
		"my-kling4": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"720P":  {OutputPricePerSecond: 0.14, InputVideoPricePerSecond: 0.08},
				"1080P": {OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.12},
			},
		},
	}

	prevAllowPrivate := system_setting.GetFetchSetting().AllowPrivateIp
	prevSSRF := system_setting.GetFetchSetting().EnableSSRFProtection
	system_setting.GetFetchSetting().AllowPrivateIp = true
	system_setting.GetFetchSetting().EnableSSRFProtection = false
	t.Cleanup(func() {
		system_setting.GetFetchSetting().AllowPrivateIp = prevAllowPrivate
		system_setting.GetFetchSetting().EnableSSRFProtection = prevSSRF
	})

	if service.GetHttpClient() == nil || service.GetSSRFProtectedHTTPClient() == nil {
		service.InitHttpClient()
	}

	refMP4 := testmedia.MP4(1000, 3200, 0, 1280, 720, false, 0) // 3.20s

	var mu sync.Mutex
	submitAuthByTask := map[string]string{}
	pollAuthByTask := map[string]string{}
	submitPaths := []string{}
	upstreamSeq := 0
	failNextTask := false

	upstreamBaseURL := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/public/ref.mp4":
			http.ServeContent(w, r, "ref.mp4", time.Unix(0, 0), bytes.NewReader(refMP4))
		case r.Method == http.MethodPost && (r.URL.Path == "/text-to-video/kling-4.0" || r.URL.Path == "/image-to-video/kling-4.0" || r.URL.Path == "/omni-video/kling-4.0"):
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			upstreamSeq++
			seq := upstreamSeq
			id := fmt.Sprintf("kling4-up-%d", seq)
			submitAuthByTask[id] = r.Header.Get("Authorization")
			submitPaths = append(submitPaths, r.URL.Path)
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"code":0,"message":"SUCCEED","request_id":"up-req-%d","data":{"id":%q,"status":"submitted"}}`, seq, id)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks":
			taskID := r.URL.Query().Get("task_ids")
			mu.Lock()
			pollAuthByTask[taskID] = r.Header.Get("Authorization")
			shouldFail := failNextTask && taskID == "kling4-up-3"
			mu.Unlock()
			if shouldFail {
				_, _ = fmt.Fprintf(w, `{"code":0,"message":"SUCCEED","request_id":"poll-req-3","data":[{"id":%q,"status":"failed","message":"safety filter blocked"}]}`, taskID)
				return
			}
			if taskID == "kling4-up-2" {
				_, _ = fmt.Fprintf(w, `{"code":0,"message":"SUCCEED","request_id":"poll-req-2","data":[{"id":%q,"status":"succeeded","create_time":1700000000000,"update_time":1700000060000,"outputs":[{"type":"video","url":"http://mock-upstream.internal/omni-out.mp4","duration":"6.0"}],"usage":{"input_duration":"3.2"},"billing":[{"charge_type":"unit","amount":"5.52","package_type":"video"}]}]}`, taskID)
				return
			}
			// Cash billing with CNY list_price=7.5, amount=6.38, duration=5.041s
			_, _ = fmt.Fprintf(w, `{"code":0,"message":"SUCCEED","request_id":"poll-req-1","data":[{"id":%q,"status":"succeeded","create_time":1700000000000,"update_time":1700000060000,"outputs":[{"type":"video","url":"http://mock-upstream.internal/t2v-out.mp4","duration":"5.041"}],"billing":[{"charge_type":"cash","cash_type":"balance","amount":"6.38","list_price":"7.5","currency":"CNY"}]}]}`, taskID)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	// Also route SSRF-protected probe client to the same in-memory upstream for ref.mp4
	probeClient := service.GetSSRFProtectedHTTPClient()
	origProbeTransport := probeClient.Transport
	probeClient.Transport = service.GetHttpClient().Transport
	t.Cleanup(func() { probeClient.Transport = origProbeTransport })

	prevFactory := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	t.Cleanup(func() { service.GetTaskAdaptorFunc = prevFactory })

	user := &model.User{Username: "kling_user", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 20_000_000}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tok-kling-e2e", Name: "kling-token", Status: common.TokenStatusEnabled, RemainQuota: 20_000_000, Group: "default"}
	require.NoError(t, db.Create(token).Error)

	// Seed an equal-priority non-Kling channel with kling-4.0 to prove native
	// Kling 4.0 routes isolate to ChannelTypeKling.
	otherBase := "http://should-not-be-called.invalid"
	otherCh := &model.Channel{Type: constant.ChannelTypeOpenAI, Name: "non-kling", Key: "sk-other", BaseURL: &otherBase, Models: "kling-4.0", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(otherCh).Error)
	zeroPriority := int64(0)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "kling-4.0", ChannelId: otherCh.Id, Enabled: true, Priority: &zeroPriority}).Error)

	// Seed multi-key Kling channel with model mapping my-kling4 -> kling-4.0.
	mapping := `{"my-kling4":"kling-4.0"}`
	klingCh := &model.Channel{
		Type:         constant.ChannelTypeKling,
		Name:         "kling-official",
		Key:          "ak_one|secret_one\nak_two|secret_two",
		BaseURL:      &upstreamBaseURL,
		Models:       "kling-4.0,my-kling4,kling-v2-6",
		Group:        "default",
		Status:       common.ChannelStatusEnabled,
		ModelMapping: &mapping,
	}
	klingCh.ChannelInfo.IsMultiKey = true
	klingCh.ChannelInfo.MultiKeySize = 2
	klingCh.ChannelInfo.MultiKeyMode = constant.MultiKeyModePolling
	klingCh.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(klingCh).Error)
	for _, m := range []string{"kling-4.0", "my-kling4", "kling-v2-6"} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: m, ChannelId: klingCh.Id, Enabled: true, Priority: &zeroPriority}).Error)
	}

	engine := setupKlingIntegrationRouter(t, user, token)
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKling))

	// 1. Validation error happens BEFORE pre-consume (0 quota deducted, 0 upstream calls).
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "/text-to-video/kling-4.0", strings.NewReader(`{"prompt":"a cat","settings":{"duration":31}}`))
	badReq.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)
	assert.Contains(t, badRec.Body.String(), "duration must be an integer from 3 to 30")
	var afterBadUser model.User
	require.NoError(t, db.First(&afterBadUser, user.Id).Error)
	assert.Equal(t, 20_000_000, afterBadUser.Quota)

	// 2. Native text-to-video submit with omitted duration -> reserves 30s * $0.20/s = 3,000,000 quota.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/text-to-video/kling-4.0", strings.NewReader(`{"prompt":"neon skyline"}`))
	req1.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	publicID1 := gjson.GetBytes(rec1.Body.Bytes(), "data.id").String()
	require.True(t, strings.HasPrefix(publicID1, "task_"), rec1.Body.String())
	assert.NotContains(t, rec1.Body.String(), "kling4-up-1")

	var task1 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID1).First(&task1).Error)
	assert.Equal(t, 3_000_000, task1.Quota)
	require.Contains(t, []string{"ak_one|secret_one", "ak_two|secret_two"}, task1.PrivateData.Key, "submission key must be snapshotted for same-credential polling")
	parts1 := strings.Split(task1.PrivateData.Key, "|")

	// Poll task 1 -> verifies same submission key used and settles at 5.041s * $0.20/s * 500000 = 504,100.
	require.NoError(t, service.UpdateVideoTasks(context.Background(), platform,
		map[int][]string{klingCh.Id: {task1.GetUpstreamTaskID()}},
		map[string]*model.Task{task1.GetUpstreamTaskID(): &task1},
	))
	assert.Equal(t, parts1[0], extractJWTIssuer(t, submitAuthByTask["kling4-up-1"], parts1[1]))
	assert.Equal(t, parts1[0], extractJWTIssuer(t, pollAuthByTask["kling4-up-1"], parts1[1]))

	var settled1 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID1).First(&settled1).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), settled1.Status)
	assert.Equal(t, 504_100, settled1.Quota)
	assert.Equal(t, "settled", settled1.PrivateData.BillingContext.VideoBilling.SettlementStatus)

	// Query task 1 via native GET /tasks, /kling/tasks, /v1/videos/:id, and /v1/video/generations/:id.
	for _, queryPath := range []string{"/tasks?task_ids=" + publicID1, "/kling/tasks?task_ids=" + publicID1} {
		qRec := httptest.NewRecorder()
		engine.ServeHTTP(qRec, httptest.NewRequest(http.MethodGet, queryPath, nil))
		require.Equal(t, http.StatusOK, qRec.Code, queryPath)
		assert.Equal(t, publicID1, gjson.GetBytes(qRec.Body.Bytes(), "data.0.id").String())
		assert.Equal(t, "succeeded", gjson.GetBytes(qRec.Body.Bytes(), "data.0.status").String())
		assert.Equal(t, "http://mock-upstream.internal/t2v-out.mp4", gjson.GetBytes(qRec.Body.Bytes(), "data.0.outputs.0.url").String())
		assert.NotContains(t, qRec.Body.String(), "kling4-up-1")
	}

	ovRec := httptest.NewRecorder()
	engine.ServeHTTP(ovRec, httptest.NewRequest(http.MethodGet, "/v1/videos/"+publicID1, nil))
	require.Equal(t, http.StatusOK, ovRec.Code)
	assert.Equal(t, publicID1, gjson.GetBytes(ovRec.Body.Bytes(), "id").String())
	assert.Equal(t, "completed", gjson.GetBytes(ovRec.Body.Bytes(), "status").String())
	assert.Equal(t, "5.041", gjson.GetBytes(ovRec.Body.Bytes(), "seconds").String())
	assert.NotContains(t, ovRec.Body.String(), "kling4-up-1")

	genRec := httptest.NewRecorder()
	engine.ServeHTTP(genRec, httptest.NewRequest(http.MethodGet, "/v1/video/generations/"+publicID1, nil))
	require.Equal(t, http.StatusOK, genRec.Code)
	assert.NotContains(t, genRec.Body.String(), "kling4-up-1")

	// 3. Omni-video via /kling/omni-video/my-kling4 (alias mapped to kling-4.0) with probed ref video.
	omniBody := fmt.Sprintf(`{"contents":[{"type":"prompt","text":"restyle <<<video_1>>>"},{"type":"feature_video","url":"%s/public/ref.mp4","id":"video_1"}],"settings":{"resolution":"720p","duration":8}}`, upstreamBaseURL)
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/kling/omni-video/my-kling4", strings.NewReader(omniBody))
	req2.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
	publicID2 := gjson.GetBytes(rec2.Body.Bytes(), "data.id").String()
	var task2 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID2).First(&task2).Error)
	// Pre-consume: (8s * $0.14 + 3.2s * $0.08) * 500000 = ($1.12 + $0.256) * 500000 = 688,000
	assert.Equal(t, 688_000, task2.Quota)
	require.Contains(t, []string{"ak_one|secret_one", "ak_two|secret_two"}, task2.PrivateData.Key)
	assert.NotEqual(t, task1.PrivateData.Key, task2.PrivateData.Key, "polling mode rotates across channel keys")
	parts2 := strings.Split(task2.PrivateData.Key, "|")

	require.NoError(t, service.UpdateVideoTasks(context.Background(), platform,
		map[int][]string{klingCh.Id: {task2.GetUpstreamTaskID()}},
		map[string]*model.Task{task2.GetUpstreamTaskID(): &task2},
	))
	assert.Equal(t, parts2[0], extractJWTIssuer(t, submitAuthByTask["kling4-up-2"], parts2[1]))
	assert.Equal(t, parts2[0], extractJWTIssuer(t, pollAuthByTask["kling4-up-2"], parts2[1]))
	var settled2 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID2).First(&settled2).Error)
	// Actual: (6.0s * $0.14 + 3.2s * $0.08) * 500000 = ($0.84 + $0.256) * 500000 = 548,000
	assert.Equal(t, 548_000, settled2.Quota)

	// 4. Failed task via /v1/videos (with mapped alias my-kling4 -> kling-4.0) refunds pre-consume completely.
	mu.Lock()
	failNextTask = true
	mu.Unlock()
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"my-kling4","prompt":"fail me","size":"1280x720","seconds":5}`))
	req3.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec3, req3)
	require.Equal(t, http.StatusOK, rec3.Code, rec3.Body.String())
	publicID3 := gjson.GetBytes(rec3.Body.Bytes(), "id").String()
	var task3 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID3).First(&task3).Error)
	// Pre-consume: 5s * $0.14 * 500000 = 350,000
	assert.Equal(t, 350_000, task3.Quota)

	require.NoError(t, service.UpdateVideoTasks(context.Background(), platform,
		map[int][]string{klingCh.Id: {task3.GetUpstreamTaskID()}},
		map[string]*model.Task{task3.GetUpstreamTaskID(): &task3},
	))
	var failed3 model.Task
	require.NoError(t, db.Where("task_id = ?", publicID3).First(&failed3).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), failed3.Status)
	assert.Zero(t, failed3.Quota)

	// Final user balance: 20,000,000 - 504,100 (task1) - 548,000 (task2) - 0 (task3 refunded) = 18,947,900
	var finalUser model.User
	require.NoError(t, db.First(&finalUser, user.Id).Error)
	assert.Equal(t, 18_947_900, finalUser.Quota)

	assert.Equal(t, []string{"/text-to-video/kling-4.0", "/omni-video/kling-4.0", "/text-to-video/kling-4.0"}, submitPaths)
	assert.Equal(t, taskkling.ModelList, channelId2Models[constant.ChannelTypeKling])
}

func TestRelayKlingTaskFetchAccessControl(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKling))
	require.NoError(t, db.Create(&model.Task{
		TaskID:      "task_owner_1",
		UserId:      10,
		ChannelId:   5,
		Platform:    platform,
		Status:      model.TaskStatusSuccess,
		Properties:  model.Properties{OriginModelName: "kling-4.0"},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "up_secret_1"},
		Data:        []byte(`{"code":0,"message":"SUCCEED","data":[{"id":"up_secret_1","status":"succeeded"}]}`),
	}).Error)

	gin.SetMode(gin.TestMode)

	// Another user cannot see task_owner_1 -> 404
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/tasks?task_ids=task_owner_1", nil)
	c.Set("id", 99)
	RelayKlingTaskFetch(c)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// Owner with disallowed token model limit -> 403
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/tasks?task_ids=task_owner_1", nil)
	c.Set("id", 10)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"other-model": true})
	RelayKlingTaskFetch(c)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// Missing task_ids -> 400
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/tasks", nil)
	c.Set("id", 10)
	RelayKlingTaskFetch(c)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestKlingLegacyAndFixedPriceRegression(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	bs := setupVideoBillingConfig(t)
	bs.BillingMode = map[string]string{}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{}

	prevPrices := ratio_setting.GetModelPriceMap()
	updatedPrices := map[string]float64{
		"kling-v2-6": 0.50,
		"kling-4.0":  0.15,
	}
	for k, v := range prevPrices {
		if _, exists := updatedPrices[k]; !exists {
			updatedPrices[k] = v
		}
	}
	ratio_setting.UpdateModelPriceByJSONString(func() string {
		b, _ := common.Marshal(updatedPrices)
		return string(b)
	}())
	t.Cleanup(func() {
		b, _ := common.Marshal(prevPrices)
		_ = ratio_setting.UpdateModelPriceByJSONString(string(b))
	})

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	var lastLegacyPath string
	var lastLegacyBody []byte
	upstreamBaseURL := useInMemoryUpstream(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos/text2video":
			lastLegacyPath = r.URL.Path
			lastLegacyBody, _ = io.ReadAll(r.Body)
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"task_id":"legacy-up-1","task_status":"submitted"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/text-to-video/kling-4.0":
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"id":"kling4-fp-1","status":"submitted"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks":
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":[{"id":"kling4-fp-1","status":"succeeded","outputs":[{"type":"video","url":"http://mock-upstream.internal/fp.mp4","duration":"5.041"}],"billing":[{"charge_type":"cash","amount":"4.25","list_price":"5","currency":"CNY"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	prevFactory := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	t.Cleanup(func() { service.GetTaskAdaptorFunc = prevFactory })

	user := &model.User{Username: "kling_legacy_user", Group: "default", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 10_000_000}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{UserId: user.Id, Key: "tok-kling-legacy", Name: "legacy-token", Status: common.TokenStatusEnabled, RemainQuota: 10_000_000, Group: "default"}
	require.NoError(t, db.Create(token).Error)

	klingCh := &model.Channel{
		Type:    constant.ChannelTypeKling,
		Name:    "kling-ch",
		Key:     "ak_leg|sec_leg",
		BaseURL: &upstreamBaseURL,
		Models:  "kling-v2-6,kling-4.0",
		Group:   "default",
		Status:  common.ChannelStatusEnabled,
	}
	klingCh.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(klingCh).Error)
	for _, m := range []string{"kling-v2-6", "kling-4.0"} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: m, ChannelId: klingCh.Id, Enabled: true}).Error)
	}

	engine := setupKlingIntegrationRouter(t, user, token)
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKling))

	// Legacy /kling/v1/videos/text2video continues working for kling-v2-6 (flat ModelPrice = $0.50 = 250,000 quota).
	recLeg := httptest.NewRecorder()
	const legacyPayload = `{"model_name":"kling-v2-6","prompt":"sunset","mode":"pro","duration":"5","cfg_scale":0,"sound":"on","watermark_info":{"enabled":false}}`
	reqLeg := httptest.NewRequest(http.MethodPost, "/kling/v1/videos/text2video", strings.NewReader(legacyPayload))
	reqLeg.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recLeg, reqLeg)
	require.Equal(t, http.StatusOK, recLeg.Code, recLeg.Body.String())
	assert.Equal(t, "/v1/videos/text2video", lastLegacyPath)
	assert.JSONEq(t, legacyPayload, string(lastLegacyBody))
	var legTask model.Task
	require.NoError(t, db.Where("task_id = ?", gjson.GetBytes(recLeg.Body.Bytes(), "id").String()).First(&legTask).Error)
	assert.Equal(t, 250_000, legTask.Quota)

	conflict := httptest.NewRequest(http.MethodPost, "/kling/v1/videos/text2video", strings.NewReader(`{"model_name":"kling-v2-6","model":"kling-v3","prompt":"test"}`))
	conflict.Header.Set("Content-Type", "application/json")
	rejected := httptest.NewRecorder()
	engine.ServeHTTP(rejected, conflict)
	require.Equal(t, http.StatusBadRequest, rejected.Code)
	assert.Contains(t, rejected.Body.String(), "model and model_name must agree")

	// Legacy /kling/v1/videos/text2video rejects kling-4.0 before pre-consume.
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/kling/v1/videos/text2video", strings.NewReader(`{"model_name":"kling-4.0","prompt":"sunset"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recBad, reqBad)
	require.Equal(t, http.StatusBadRequest, recBad.Code)
	assert.Contains(t, recBad.Body.String(), "not supported on legacy /kling/v1/videos")

	// Fixed ModelPrice mode charges the configured $0.15 per request, regardless of duration or vendor price.
	recFP := httptest.NewRecorder()
	reqFP := httptest.NewRequest(http.MethodPost, "/text-to-video/kling-4.0", strings.NewReader(`{"prompt":"sunset","settings":{"duration":5}}`))
	reqFP.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recFP, reqFP)
	require.Equal(t, http.StatusOK, recFP.Code, recFP.Body.String())
	fpID := gjson.GetBytes(recFP.Body.Bytes(), "data.id").String()
	var fpTask model.Task
	require.NoError(t, db.Where("task_id = ?", fpID).First(&fpTask).Error)
	assert.Equal(t, 75_000, fpTask.Quota)

	require.NoError(t, service.UpdateVideoTasks(context.Background(), platform,
		map[int][]string{klingCh.Id: {fpTask.GetUpstreamTaskID()}},
		map[string]*model.Task{fpTask.GetUpstreamTaskID(): &fpTask},
	))
	var fpDone model.Task
	require.NoError(t, db.Where("task_id = ?", fpID).First(&fpDone).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), fpDone.Status)
	assert.Equal(t, 75_000, fpDone.Quota, "fixed ModelPrice site pricing must not be overwritten by vendor CNY list_price")
}
