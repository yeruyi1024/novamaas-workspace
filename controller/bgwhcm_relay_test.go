package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	taskbgwhcm "github.com/QuantumNous/new-api/relay/channel/task/bgwhcm"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupBGWHCMIntegrationTest(t *testing.T) *gorm.DB {
	t.Helper()
	initModelListColumnNames(t)
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Task{},
		&model.TaskRequestBody{},
		&model.AssetWebhookEndpoint{},
		&model.AssetWebhookDelivery{},
		&model.Channel{},
		&model.GroupChannelRatio{},
		&model.Ability{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.BillingAccount{},
		&model.BillingAccountEvent{},
		&model.BillingEntry{},
		&model.BillingHour{},
		&model.BillingOperation{},
		&model.BillingStatement{},
		&model.StorageObject{},
		&model.StoragePolicy{},
		&model.StorageProfile{},
		&model.StorageCredential{},
		&model.UserSubscription{},
		&model.CostAccountingSnapshot{},
	))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousCache, previousRedis, previousBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	previousLog := common.LogConsumeEnabled
	previousDBType := common.MainDatabaseType()
	previousRetryTimes := common.RetryTimes
	previousAdaptorFunc := service.GetTaskAdaptorFunc
	previousModelPrice := ratio_setting.ModelPrice2JSONString()
	previousGroupRatio := ratio_setting.GroupRatio2JSONString()
	previousFetchSetting := *system_setting.GetFetchSetting()
	previousRelayTimeout := common.RelayTimeout
	previousTaskQueryLimit := constant.TaskQueryLimit
	previousTaskTimeoutMinutes := constant.TaskTimeoutMinutes

	model.DB, model.LOG_DB = db, db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	common.RelayTimeout = 0
	constant.TaskQueryLimit = 1000
	constant.TaskTimeoutMinutes = 1440
	system_setting.GetFetchSetting().EnableSSRFProtection = false
	service.InitHttpClient()

	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{
		"wan3.0-video-480p": 0.2,
		"wan3.0-video-720p": 0.4,
		"wan3.0-video-1080p": 0.8
	}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default": 1, "wan-bgwhcm-test": 0.8}`))

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousDBType)
		common.MemoryCacheEnabled = previousCache
		common.RedisEnabled = previousRedis
		common.BatchUpdateEnabled = previousBatch
		common.LogConsumeEnabled = previousLog
		common.RetryTimes = previousRetryTimes
		service.GetTaskAdaptorFunc = previousAdaptorFunc
		common.RelayTimeout = previousRelayTimeout
		constant.TaskQueryLimit = previousTaskQueryLimit
		constant.TaskTimeoutMinutes = previousTaskTimeoutMinutes
		*system_setting.GetFetchSetting() = previousFetchSetting
		_ = ratio_setting.UpdateModelPriceByJSONString(previousModelPrice)
		_ = ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatio)
		service.InitHttpClient()
		_ = sqlDB.Close()
	})
	return db
}

func seedBGWHCMTestEntities(t *testing.T, db *gorm.DB, userQuota, tokenQuota int, group, baseURL, key string) (*model.User, *model.Token, *model.Channel) {
	t.Helper()
	user := &model.User{
		Username: "bgw_tester",
		Group:    group,
		Status:   common.UserStatusEnabled,
		Quota:    userQuota,
	}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{
		UserId:         user.Id,
		Key:            "tok-bgw-test",
		Name:           "bgw-token",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    tokenQuota,
		UnlimitedQuota: false,
		Group:          group,
	}
	require.NoError(t, db.Create(token).Error)
	channel := &model.Channel{
		Type:     constant.ChannelTypeBGWHCM,
		Name:     "BGWHCM_WAN_TRIAL",
		Key:      key,
		BaseURL:  &baseURL,
		Models:   strings.Join(taskbgwhcm.ModelList, ","),
		Group:    group,
		Status:   common.ChannelStatusEnabled,
		Priority: common.GetPointer(int64(10)),
		Weight:   common.GetPointer(uint(10)),
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, db.Create(channel).Error)
	for _, m := range taskbgwhcm.ModelList {
		require.NoError(t, db.Create(&model.Ability{
			Group:     group,
			Model:     m,
			ChannelId: channel.Id,
			Enabled:   true,
			Priority:  channel.Priority,
			Weight:    10,
		}).Error)
	}
	return user, token, channel
}

func newBGWHCMSubmitContext(t *testing.T, path, body string, user *model.User, token *model.Token, channel *model.Channel, group, modelName string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })

	c.Set("id", user.Id)
	c.Set("username", user.Username)
	c.Set("group", group)
	c.Set("token_id", token.Id)
	c.Set("token_name", token.Name)
	c.Set("token_key", token.Key)
	c.Set("token_unlimited_quota", token.UnlimitedQuota)
	c.Set("token_group", group)
	c.Set("user_quota", user.Quota)
	c.Set("model", modelName)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
	common.SetContextKey(c, constant.ContextKeyUserGroup, group)
	common.SetContextKey(c, common.RequestIdKey, "req-bgw-test")
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, channel, modelName))
	return c, w
}

func TestBGWHCM_A00_C01_EndToEndSubmitPollQueryDownloadAndBilling(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)

	var postCount atomic.Int32
	var getCount atomic.Int32
	var submittedBody []byte
	var mediaHits atomic.Int32

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mediaHits.Add(1)
		assert.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte("MP4-BYTES"))
	}))
	t.Cleanup(mediaServer.Close)
	directVideoURL := mediaServer.URL + "/clip.mp4?sig=ok"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/portal/jobs" {
			postCount.Add(1)
			assert.Equal(t, "Bearer bgw-key-1", r.Header.Get("Authorization"))
			submittedBody, _ = io.ReadAll(r.Body)
			id := gjson.GetBytes(submittedBody, "id").String()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(fmt.Sprintf(`{
				"id":%q,"job_id":"j_upstream_01","status":"queued","progress":0,"copies":1,
				"balance":8888.88,"cost":9.9,"tasks":[{"index":1,"status":"queued"}]
			}`, id)))
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/portal/jobs/") {
			n := getCount.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/api/portal/jobs/")
			assert.Equal(t, "Bearer bgw-key-1", r.Header.Get("Authorization"))
			if n == 1 {
				_, _ = w.Write([]byte(fmt.Sprintf(`{
					"id":%q,"progress":45,"balance":8878.98,
					"tasks":[{"index":1,"status":"running","progress":45}]
				}`, id)))
				return
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{
				"id":%q,"progress":100,"balance":8878.98,"cost":9.9,
				"tasks":[{"index":1,"status":"succeeded","seconds":15,"gen_seconds":98.4,"video_url":%q}]
			}`, id, directVideoURL)))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(upstream.Close)

	// Initial quota: 10000. 720p price = 0.4 * 500000 = 200000 per sec; wait: QuotaPerUnit = 500000!
	// 0.4 * 500000 * 15 * 0.8 = 2,400,000 quota units.
	const initialQuota = 5_000_000
	expectedCharge := int(0.4 * common.QuotaPerUnit * 15 * 0.8)
	user, token, channel := seedBGWHCMTestEntities(t, db, initialQuota, initialQuota, "wan-bgwhcm-test", upstream.URL, "bgw-key-1")

	reqJSON := `{
		"input": {"prompt": "竖屏实拍，镜头固定。\n0–15秒，窗帘随微风摆动。"},
		"model": "wan3.0-video-720p",
		"parameters": {"resolution": "720P", "duration": 15, "ratio": "9:16"}
	}`
	c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-720p")
	RelayTask(c)

	require.Equal(t, http.StatusOK, w.Code)
	assert.EqualValues(t, 1, postCount.Load())
	publicTaskID := gjson.GetBytes(w.Body.Bytes(), "id").String()
	require.NotEmpty(t, publicTaskID)
	assert.Equal(t, publicTaskID, gjson.GetBytes(w.Body.Bytes(), "task_id").String())
	assert.Equal(t, "wan3.0-video-720p", gjson.GetBytes(w.Body.Bytes(), "model").String())
	assert.Equal(t, "720P", gjson.GetBytes(submittedBody, "resolution").String())
	assert.Equal(t, int64(15), gjson.GetBytes(submittedBody, "duration").Int())
	assert.Equal(t, "9:16", gjson.GetBytes(submittedBody, "ratio").String())
	assert.Equal(t, int64(1), gjson.GetBytes(submittedBody, "copies").Int())

	// Verify billing deducted exact seconds * tierPrice * groupRatio ONCE.
	var reloadedUser model.User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	assert.Equal(t, initialQuota-expectedCharge, reloadedUser.Quota)

	// Verify persisted task binds original key, upstream ID, billing context, and has zero balance leak.
	var savedTask model.Task
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&savedTask).Error)
	assert.Equal(t, "bgw-key-1", savedTask.PrivateData.Key)
	assert.Equal(t, publicTaskID, savedTask.PrivateData.UpstreamTaskID)
	assert.Equal(t, expectedCharge, savedTask.Quota)
	assert.Equal(t, 15.0, savedTask.PrivateData.BillingContext.OtherRatios["seconds"])
	assert.NotContains(t, string(savedTask.Data), "8888")
	assert.NotContains(t, string(savedTask.Data), "balance")

	// Poll #1 -> IN_PROGRESS (45%)
	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&savedTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), savedTask.Status)
	assert.Equal(t, "45%", savedTask.Progress)

	// Poll #2 -> SUCCESS
	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&savedTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), savedTask.Status)
	assert.Equal(t, directVideoURL, savedTask.PrivateData.ResultURL)
	assert.NotContains(t, string(savedTask.Data), "8878")
	assert.NotContains(t, string(savedTask.Data), "balance")
	assert.NotContains(t, string(savedTask.Data), "cost")

	// Poll history also has sensitive balance/cost stripped.
	pollEntries, err := model.ListTaskPollHistory(context.Background(), publicTaskID, 0, 10)
	require.NoError(t, err)
	require.NotEmpty(t, pollEntries)
	for _, entry := range pollEntries {
		assert.NotContains(t, string(entry.Response), "8878")
		assert.NotContains(t, string(entry.Response), `"balance"`)
		assert.NotContains(t, string(entry.Response), `"cost"`)
	}

	// Query via /v1/videos/:task_id
	oaiRec := httptest.NewRecorder()
	oaiCtx, _ := gin.CreateTestContext(oaiRec)
	oaiCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+publicTaskID, nil)
	oaiCtx.Request.RequestURI = "/v1/videos/" + publicTaskID
	oaiCtx.Params = gin.Params{{Key: "task_id", Value: publicTaskID}}
	oaiCtx.Set("id", user.Id)
	oaiCtx.Set("relay_mode", relayconstant.RelayModeVideoFetchByID)
	RelayTaskFetch(oaiCtx)
	require.Equal(t, http.StatusOK, oaiRec.Code)
	assert.Equal(t, "completed", gjson.GetBytes(oaiRec.Body.Bytes(), "status").String())
	assert.Equal(t, directVideoURL, gjson.GetBytes(oaiRec.Body.Bytes(), "metadata.url").String())

	// Query via /v1/video/generations/:task_id (ZERO extra upstream GETs!)
	beforeGenGets := getCount.Load()
	genRec := httptest.NewRecorder()
	genCtx, _ := gin.CreateTestContext(genRec)
	genCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/"+publicTaskID, nil)
	genCtx.Request.RequestURI = "/v1/video/generations/" + publicTaskID
	genCtx.Params = gin.Params{{Key: "task_id", Value: publicTaskID}}
	genCtx.Set("id", user.Id)
	genCtx.Set("relay_mode", relayconstant.RelayModeVideoFetchByID)
	RelayTaskFetch(genCtx)
	require.Equal(t, http.StatusOK, genRec.Code)
	assert.Equal(t, beforeGenGets, getCount.Load(), "BGWHCM generic query must read local task without extra upstream GET")
	assert.Equal(t, "succeeded", gjson.GetBytes(genRec.Body.Bytes(), "data.status").String())
	assert.Equal(t, directVideoURL, gjson.GetBytes(genRec.Body.Bytes(), "data.url").String())
	assert.Equal(t, directVideoURL, gjson.GetBytes(genRec.Body.Bytes(), "data.result_url").String())

	// Download via /v1/videos/:task_id/content redirects directly to CDN URL.
	dlRec := httptest.NewRecorder()
	dlCtx, _ := gin.CreateTestContext(dlRec)
	dlCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+publicTaskID+"/content", nil)
	dlCtx.Params = gin.Params{{Key: "task_id", Value: publicTaskID}}
	dlCtx.Set("id", user.Id)
	VideoProxy(dlCtx)
	assert.Equal(t, http.StatusFound, dlRec.Code)
	assert.Equal(t, directVideoURL, dlRec.Header().Get("Location"))
}

func TestBGWHCMConfiguredModelForwarding(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	const publicModel = "new-video-720p"
	const upstreamModel = "new-video-prime"
	const group = "wan-bgwhcm-test"
	const initialQuota = 5_000_000
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"new-video-720p":0.4}`))

	var postCount atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		postCount.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/portal/jobs", r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, upstreamModel, gjson.GetBytes(raw, "model").String())
		assert.Equal(t, "720P", gjson.GetBytes(raw, "resolution").String())
		assert.EqualValues(t, 2, gjson.GetBytes(raw, "duration").Int())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id":%q,"status":"queued","copies":1,"tasks":[{"index":1,"status":"queued"}]}`, gjson.GetBytes(raw, "id").String())
	}))
	t.Cleanup(upstream.Close)

	user, token, channel := seedBGWHCMTestEntities(t, db, initialQuota, initialQuota, group, upstream.URL, "bgw-key")
	channel.Models = publicModel
	channel.ModelMapping = common.GetPointer(`{"new-video-720p":"new-video-prime"}`)

	submit := func(modelName, parameters string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":%q,"input":{"prompt":"a cat"},"parameters":%s}`, modelName, parameters)
		c, w := newBGWHCMSubmitContext(t, "/v1/videos", body, user, token, channel, group, modelName)
		RelayTask(c)
		return w
	}

	unlisted := submit("other-video-720p", `{"duration":2}`)
	assert.Equal(t, http.StatusBadRequest, unlisted.Code)
	assert.Equal(t, "unsupported_model", gjson.GetBytes(unlisted.Body.Bytes(), "code").String())
	mismatch := submit(publicModel, `{"duration":2,"resolution":"1080P"}`)
	assert.Equal(t, http.StatusBadRequest, mismatch.Code)
	assert.Equal(t, "resolution_tier_mismatch", gjson.GetBytes(mismatch.Body.Bytes(), "code").String())
	assert.Zero(t, postCount.Load())

	channel.ParamOverride = common.GetPointer(`{"operations":[{"path":"parameters.resolution","mode":"set","value":"720P"}]}`)
	accepted := submit(publicModel, `{"duration":2,"resolution":"1080P"}`)
	require.Equal(t, http.StatusOK, accepted.Code, accepted.Body.String())
	assert.EqualValues(t, 1, postCount.Load())
	assert.Equal(t, publicModel, gjson.GetBytes(accepted.Body.Bytes(), "model").String())

	var task model.Task
	require.NoError(t, db.Where("task_id = ?", gjson.GetBytes(accepted.Body.Bytes(), "id").String()).First(&task).Error)
	assert.Equal(t, int(0.4*common.QuotaPerUnit*2*0.8), task.Quota)
}

func TestBGWHCM_C01_InsufficientQuotaBlocksBeforeUpstreamPost(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	var postCount atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		postCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	// Need 2,400,000 for 15s 720P; give user only 100.
	user, token, channel := seedBGWHCMTestEntities(t, db, 100, 100, "wan-bgwhcm-test", upstream.URL, "bgw-key")
	reqJSON := `{"model":"wan3.0-video-720p","input":{"prompt":"short"},"parameters":{"resolution":"720P","duration":15}}`
	c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-720p")
	RelayTask(c)

	assert.NotEqual(t, http.StatusOK, w.Code)
	assert.Zero(t, postCount.Load(), "insufficient quota must never send upstream POST")
	var taskCount int64
	require.NoError(t, db.Model(&model.Task{}).Count(&taskCount).Error)
	assert.Zero(t, taskCount)
}

func TestBGWHCM_B02_C02_FailureSingleRefundAndOriginalAccountPollingAfterKeyRotationAndDisable(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	var pollAuths []string
	var pollStep atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			id := gjson.GetBytes(body, "id").String()
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_fail","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
			return
		}
		pollAuths = append(pollAuths, r.Header.Get("Authorization"))
		id := strings.TrimPrefix(r.URL.Path, "/api/portal/jobs/")
		step := pollStep.Add(1)
		switch step {
		case 1:
			// Transient 404 / visibility delay must NOT fail task or refund!
			w.WriteHeader(http.StatusNotFound)
		case 2:
			// Mismatched ID must NOT fail task or overwrite data!
			_, _ = w.Write([]byte(`{"id":"wrong_other_task","tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/wrong.mp4"}]}`))
		default:
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"tasks":[{"index":1,"status":"failed","error":"参考图片无法读取"}]}`, id)))
		}
	}))
	t.Cleanup(upstream.Close)

	const initialQuota = 5_000_000
	user, token, channel := seedBGWHCMTestEntities(t, db, initialQuota, initialQuota, "wan-bgwhcm-test", upstream.URL, "original-submit-key")
	reqJSON := `{"model":"wan3.0-video-720p","input":{"prompt":"fail test"},"parameters":{"resolution":"720P","duration":5}}`
	c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-720p")
	RelayTask(c)
	require.Equal(t, http.StatusOK, w.Code)
	publicTaskID := gjson.GetBytes(w.Body.Bytes(), "id").String()

	// Rotate channel key AND disable channel for new traffic after submit!
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"key":    "rotated-new-key",
		"status": common.ChannelStatusManuallyDisabled,
	}).Error)

	// Poll #1 (404) & Poll #2 (wrong ID): task must stay non-terminal and unrefunded!
	service.RunTaskPollingOnce(context.Background(), nil)
	service.RunTaskPollingOnce(context.Background(), nil)
	var midTask model.Task
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&midTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusQueued), midTask.Status)
	assert.Greater(t, midTask.Quota, 0)

	// Poll #3 (failed): CAS transitions to FAILURE and refunds exact quota ONCE!
	service.RunTaskPollingOnce(context.Background(), nil)
	var doneTask model.Task
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&doneTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), doneTask.Status)
	assert.Equal(t, "参考图片无法读取", doneTask.FailReason)
	assert.Zero(t, doneTask.Quota)

	// Duplicate RefundTaskQuota call must be a no-op (no double refund!).
	assert.True(t, service.RefundTaskQuota(context.Background(), &doneTask, "duplicate"))

	// Every poll used the ORIGINAL submission key even after key rotation and channel disable!
	require.Len(t, pollAuths, 3)
	for _, auth := range pollAuths {
		assert.Equal(t, "Bearer original-submit-key", auth)
	}

	// Net wallet, token quota, user used quota, and channel used quota are all restored to exact baseline!
	var finalUser model.User
	require.NoError(t, db.First(&finalUser, user.Id).Error)
	assert.Equal(t, initialQuota, finalUser.Quota)
	assert.Equal(t, 0, finalUser.UsedQuota)

	var finalToken model.Token
	require.NoError(t, db.First(&finalToken, token.Id).Error)
	assert.Equal(t, initialQuota, finalToken.RemainQuota)

	var finalChannel model.Channel
	require.NoError(t, db.First(&finalChannel, channel.Id).Error)
	assert.Zero(t, finalChannel.UsedQuota)

	var refundLogs int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refundLogs).Error)
	assert.Equal(t, int64(1), refundLogs)
}

func TestBGWHCM_B06_SubmitUnknownBlocksFailoverToBackupAliAndRecoversOnPoll(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	common.RetryTimes = 2

	var bgwPosts atomic.Int32
	var bgwGets atomic.Int32
	var aliPosts atomic.Int32

	bgwServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			bgwPosts.Add(1)
			// Return 502 after accepting job asynchronously (simulate response lost / gateway error)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if r.Method == http.MethodGet {
			n := bgwGets.Add(1)
			if n == 1 {
				// Immediate probe during submit hits visibility delay -> 404
				w.WriteHeader(http.StatusNotFound)
				return
			}
			// Later background poll finds the job succeeded!
			id := strings.TrimPrefix(r.URL.Path, "/api/portal/jobs/")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"progress":100,"tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/recovered.mp4"}]}`, id)))
		}
	}))
	t.Cleanup(bgwServer.Close)

	aliServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		aliPosts.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(aliServer.Close)

	user, token, bgwCh := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "wan-bgwhcm-test", bgwServer.URL, "bgw-key")
	// Add a backup Ali channel in the same group for the same model!
	aliBase := aliServer.URL
	aliCh := &model.Channel{
		Type:     constant.ChannelTypeAli,
		Name:     "ALI_BACKUP",
		Key:      "ali-key",
		BaseURL:  &aliBase,
		Models:   "wan3.0-video-720p",
		Group:    "wan-bgwhcm-test",
		Status:   common.ChannelStatusEnabled,
		Priority: common.GetPointer(int64(1)),
		Weight:   common.GetPointer(uint(10)),
	}
	require.NoError(t, db.Create(aliCh).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "wan-bgwhcm-test",
		Model:     "wan3.0-video-720p",
		ChannelId: aliCh.Id,
		Enabled:   true,
		Priority:  aliCh.Priority,
		Weight:    10,
	}).Error)

	reqJSON := `{"model":"wan3.0-video-720p","input":{"prompt":"unknown submit"},"parameters":{"resolution":"720P","duration":5}}`
	c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, bgwCh, "wan-bgwhcm-test", "wan3.0-video-720p")
	RelayTask(c)

	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, "submit_status_unknown", gjson.GetBytes(w.Body.Bytes(), "code").String())
	publicTaskID := gjson.GetBytes(w.Body.Bytes(), "data.task_id").String()
	require.NotEmpty(t, publicTaskID)
	assert.EqualValues(t, 1, bgwPosts.Load(), "must not send duplicate POST to BGWHCM")
	assert.Zero(t, aliPosts.Load(), "backup Ali channel must receive ZERO requests when BGWHCM submit outcome is unknown")

	// Task is persisted as SUBMITTED and later recovered by background polling!
	var savedTask model.Task
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&savedTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSubmitted), savedTask.Status)

	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&savedTask).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), savedTask.Status)
	assert.Equal(t, "https://media.example.com/recovered.mp4", savedTask.PrivateData.ResultURL)
}

func TestBGWHCM_C04_VideoProxyRelativeDownloadRedirectStripsAuthAndExpiredReturns410(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)

	var cdnAuthHeader string
	var cdnRangeHeader string
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cdnAuthHeader = r.Header.Get("Authorization")
		cdnRangeHeader = r.Header.Get("Range")
		w.Header().Set("Content-Type", "video/mp4")
		if cdnRangeHeader != "" {
			w.Header().Set("Content-Range", "bytes 0-3/8")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("0123"))
			return
		}
		_, _ = w.Write([]byte("01234567"))
	}))
	t.Cleanup(cdn.Close)

	var portalAuthHeader string
	portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		portalAuthHeader = r.Header.Get("Authorization")
		assert.Equal(t, "/api/portal/tasks/t_01/video", r.URL.Path)
		http.Redirect(w, r, cdn.URL+"/signed.mp4", http.StatusFound)
	}))
	t.Cleanup(portal.Close)

	base := portal.URL
	channel := &model.Channel{
		Id:      620,
		Type:    constant.ChannelTypeBGWHCM,
		Name:    "bgw-proxy-test",
		Key:     "rotated-key",
		BaseURL: &base,
		Status:  common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(channel).Error)

	// 1. Relative download_url -> proxy mode with original task key, redirect strips Authorization, forwards Range 206.
	require.NoError(t, db.Create(&model.Task{
		TaskID:    "task_rel_dl",
		UserId:    7,
		ChannelId: channel.Id,
		Status:    model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			Key:       "orig-task-key",
			ResultURL: "https://gateway.example.com/v1/videos/task_rel_dl/content",
		},
		Data: json.RawMessage(`{"id":"task_rel_dl","status":"succeeded","download_path":"/api/portal/tasks/t_01/video"}`),
	}).Error)

	infoRec := httptest.NewRecorder()
	infoCtx, _ := gin.CreateTestContext(infoRec)
	infoCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_rel_dl/content-info", nil)
	infoCtx.Params = gin.Params{{Key: "task_id", Value: "task_rel_dl"}}
	infoCtx.Set("id", 7)
	GetVideoContentInfo(infoCtx)
	require.Equal(t, http.StatusOK, infoRec.Code)
	assert.Equal(t, "proxy", gjson.GetBytes(infoRec.Body.Bytes(), "data.delivery_mode").String())

	dlRec := httptest.NewRecorder()
	dlCtx, _ := gin.CreateTestContext(dlRec)
	dlCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_rel_dl/content", nil)
	dlCtx.Request.Header.Set("Range", "bytes=0-3")
	dlCtx.Params = gin.Params{{Key: "task_id", Value: "task_rel_dl"}}
	dlCtx.Set("id", 7)
	VideoProxy(dlCtx)
	assert.Equal(t, http.StatusPartialContent, dlRec.Code)
	assert.Equal(t, "0123", dlRec.Body.String())
	assert.Equal(t, "private, no-store", dlRec.Header().Get("Cache-Control"))
	assert.Equal(t, "Bearer orig-task-key", portalAuthHeader)
	assert.Empty(t, cdnAuthHeader, "Authorization must be stripped on redirect to external CDN")
	assert.Equal(t, "bytes=0-3", cdnRangeHeader)

	// 2. Expired video returns 410 Gone on both content-info and content.
	expiredAt := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	require.NoError(t, db.Create(&model.Task{
		TaskID:    "task_expired",
		UserId:    7,
		ChannelId: channel.Id,
		Status:    model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			ResultURL: cdn.URL + "/expired.mp4",
		},
		Data: json.RawMessage(fmt.Sprintf(`{"id":"task_expired","status":"succeeded","expires_at":%q}`, expiredAt)),
	}).Error)

	expRec := httptest.NewRecorder()
	expCtx, _ := gin.CreateTestContext(expRec)
	expCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_expired/content", nil)
	expCtx.Params = gin.Params{{Key: "task_id", Value: "task_expired"}}
	expCtx.Set("id", 7)
	VideoProxy(expCtx)
	assert.Equal(t, http.StatusGone, expRec.Code)

	// 3. Self-proxy URL without valid download_path returns 502 (no self-referential loop).
	require.NoError(t, db.Create(&model.Task{
		TaskID:    "task_self_loop",
		UserId:    7,
		ChannelId: channel.Id,
		Status:    model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://gateway.example.com/v1/videos/task_self_loop/content",
		},
		Data: json.RawMessage(`{"id":"task_self_loop","status":"succeeded"}`),
	}).Error)
	loopRec := httptest.NewRecorder()
	loopCtx, _ := gin.CreateTestContext(loopRec)
	loopCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_self_loop/content", nil)
	loopCtx.Params = gin.Params{{Key: "task_id", Value: "task_self_loop"}}
	loopCtx.Set("id", 7)
	VideoProxy(loopCtx)
	assert.Equal(t, http.StatusBadGateway, loopRec.Code)
}

func TestBGWHCMDownloadFallsBackToAnEnabledChannelKey(t *testing.T) {
	base := "https://supplier.example"
	channel := &model.Channel{
		BaseURL: &base,
		Key:     "disabled-key\nenabled-key",
	}
	channel.ChannelInfo.IsMultiKey = true
	channel.ChannelInfo.MultiKeyStatusList = map[int]int{0: common.ChannelStatusManuallyDisabled}
	task := &model.Task{
		Data: json.RawMessage(`{"download_path":"/api/portal/tasks/t_01/video"}`),
	}

	downloadURL, key, err := resolveBGWHCMDownloadURL(channel, task)
	require.NoError(t, err)
	assert.Equal(t, base+"/api/portal/tasks/t_01/video", downloadURL)
	assert.Equal(t, "enabled-key", key)
}

func TestBGWHCM_C05_ChannelRegistrationModelsAndHealthCheckGuard(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	assert.Equal(t, "BGWHCM", constant.GetChannelTypeName(constant.ChannelTypeBGWHCM))
	require.Greater(t, len(constant.ChannelBaseURLs), constant.ChannelTypeBGWHCM)
	assert.Equal(t, "https://www.bgwhcm.com", constant.ChannelBaseURLs[constant.ChannelTypeBGWHCM])
	assert.True(t, constant.ShouldStoreVideoTaskRequestBody(constant.ChannelTypeBGWHCM))
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, common.GetEndpointTypesByChannelType(constant.ChannelTypeBGWHCM, "wan3.0-video-720p"))

	// DashboardListModels & ChannelListModels expose all 3 BGWHCM models.
	assert.Equal(t, taskbgwhcm.ModelList, channelId2Models[constant.ChannelTypeBGWHCM])
	for _, m := range taskbgwhcm.ModelList {
		_, exists := openAIModelsMap[m]
		assert.True(t, exists, "openAIModelsMap should contain %s", m)
	}

	// fetchChannelUpstreamModelIDs returns static model list without making HTTP requests.
	var hits atomic.Int32
	fakeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(fakeServer.Close)
	base := fakeServer.URL
	ch := &model.Channel{
		Id:      777,
		Type:    constant.ChannelTypeBGWHCM,
		Name:    "BGWHCM_TEST",
		Key:     "bgw-key",
		BaseURL: &base,
		Models:  "wan3.0-video-720p",
		Status:  common.ChannelStatusEnabled,
		AutoBan: common.GetPointer(1),
	}
	require.NoError(t, db.Create(ch).Error)

	fetched, err := fetchChannelUpstreamModelIDs(ch)
	require.NoError(t, err)
	assert.ElementsMatch(t, taskbgwhcm.ModelList, fetched)
	assert.Zero(t, hits.Load())

	// Channel test returns unsupported without sending any chat or paid video probe,
	// and automatic health check does NOT auto-disable the channel.
	res := testChannel(context.Background(), ch, 1, "wan3.0-video-720p", "", false)
	require.ErrorContains(t, res.localErr, "BGWHCM channel test is not supported")
	assert.Nil(t, res.newAPIError)
	assert.Zero(t, hits.Load())

	summary := testChannelForHealthCheck(context.Background(), ch, 1, true, 10_000)
	assert.Equal(t, 0, summary.Disabled)
	assert.Zero(t, hits.Load())
}

func TestBGWHCM_B05_PersistFailureDoesNotReturnFake200AndCrashIntentRecoversOnPoll(t *testing.T) {
	// 1. Simulated crash right after pre-insert + POST (NOT_START row left in DB):
	//    after restart, RunTaskPollingOnce polls with original key and completes cleanly.
	db := setupBGWHCMIntegrationTest(t)
	var polledAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polledAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task_crashed_after_post","progress":100,"tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/after-crash.mp4"}]}`))
	}))
	t.Cleanup(upstream.Close)

	user, token, ch := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "wan-bgwhcm-test", upstream.URL, "rotated-after-restart")
	crashedTask := &model.Task{
		TaskID:     "task_crashed_after_post",
		Platform:   constant.TaskPlatform("62"),
		UserId:     user.Id,
		Group:      "wan-bgwhcm-test",
		ChannelId:  ch.Id,
		Quota:      800000,
		Action:     constant.TaskActionTextGenerate,
		Status:     model.TaskStatusNotStart,
		Progress:   "0%",
		SubmitTime: time.Now().Unix(),
		Properties: model.Properties{OriginModelName: "wan3.0-video-720p"},
		PrivateData: model.TaskPrivateData{
			Key:            "pre-crash-original-key",
			UpstreamTaskID: "task_crashed_after_post",
			TokenId:        token.Id,
		},
	}
	require.NoError(t, db.Create(crashedTask).Error)

	// 1a. Brand-new NOT_START pre-submit intent row (in-flight POST grace window)
	//     must not be prematurely polled.
	service.RunTaskPollingOnce(context.Background(), nil)
	var recovered model.Task
	require.NoError(t, db.Where("task_id = ?", "task_crashed_after_post").First(&recovered).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusNotStart), recovered.Status)
	assert.Empty(t, polledAuth)

	// 1b. Once past the 30s grace window (crashed submission), polling recovers it
	//     using the original submission key.
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "task_crashed_after_post").
		Update("submit_time", time.Now().Unix()-60).Error)
	service.RunTaskPollingOnce(context.Background(), nil)
	require.NoError(t, db.Where("task_id = ?", "task_crashed_after_post").First(&recovered).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), recovered.Status)
	assert.Equal(t, "https://media.example.com/after-crash.mp4", recovered.PrivateData.ResultURL)
	assert.Equal(t, "Bearer pre-crash-original-key", polledAuth)

	// 2. DB failure during post-submit persist must NEVER return fake HTTP 200 OK.
	db2 := setupBGWHCMIntegrationTest(t)
	sqlDB2, err := db2.DB()
	require.NoError(t, err)
	upstream2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		id := gjson.GetBytes(body, "id").String()
		// Close SQLite right when upstream accepts POST, simulating DB loss before final update.
		_ = sqlDB2.Close()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_db_down","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
	}))
	t.Cleanup(upstream2.Close)

	user2, token2, ch2 := seedBGWHCMTestEntities(t, db2, 5_000_000, 5_000_000, "wan-bgwhcm-test", upstream2.URL, "bgw-key-2")
	reqJSON := `{"model":"wan3.0-video-720p","input":{"prompt":"db failure test"},"parameters":{"resolution":"720P","duration":5}}`
	c2, w2 := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user2, token2, ch2, "wan-bgwhcm-test", "wan3.0-video-720p")
	RelayTask(c2)

	assert.Equal(t, http.StatusInternalServerError, w2.Code)
	assert.Equal(t, "task_persist_failed", gjson.GetBytes(w2.Body.Bytes(), "code").String())
	assert.NotEmpty(t, gjson.GetBytes(w2.Body.Bytes(), "data.task_id").String())
}

type bgwhcmRelayMockDriver struct {
	objects     map[string][]byte
	putCount    int
	deleteCount int
	failPut     bool
}

func (d *bgwhcmRelayMockDriver) PutObject(_ context.Context, objectKey, _ string, _ int64, body io.Reader) (string, error) {
	d.putCount++
	if d.failPut {
		return "", errors.New("mock oss put error")
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	d.objects[objectKey] = data
	return fmt.Sprintf("etag-%d", d.putCount), nil
}

func (d *bgwhcmRelayMockDriver) GetObject(_ context.Context, objectKey string) (io.ReadCloser, error) {
	data, ok := d.objects[objectKey]
	if !ok {
		return nil, errors.New("missing object")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (d *bgwhcmRelayMockDriver) PresignGet(_ context.Context, objectKey string, ttl time.Duration, _ ...storageService.ObjectGetOptions) (string, error) {
	return fmt.Sprintf("https://oss-mock.example.com/%s?x-oss-credential=LTAI-live/20261208/cn-hangzhou/oss/aliyun_v4_request&x-oss-signature=live-sig-%d&x-oss-expires=%d",
		strings.TrimLeft(objectKey, "/"), d.putCount, int64(ttl/time.Second)), nil
}

func (d *bgwhcmRelayMockDriver) DeleteObject(_ context.Context, objectKey string) error {
	d.deleteCount++
	delete(d.objects, objectKey)
	return nil
}

func seedBGWHCMRelayStoragePolicy(t *testing.T, db *gorm.DB, enabled bool) *bgwhcmRelayMockDriver {
	t.Helper()
	profile := &model.StorageProfile{
		Name:         "relay-mock-oss",
		ProviderType: model.StorageProviderAliyunOSS,
		Status:       model.StorageProfileStatusEnabled,
		Endpoint:     "https://oss-cn-hangzhou.aliyuncs.com",
		Region:       "cn-hangzhou",
		Bucket:       "test-media-bucket",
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
	policy.Enabled = enabled
	require.NoError(t, db.Create(policy).Error)

	driver := &bgwhcmRelayMockDriver{objects: make(map[string][]byte)}
	t.Cleanup(storageService.SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (storageService.ObjectDriver, error) {
		return driver, nil
	}))
	return driver
}

func TestBGWHCM_FirstFrameImageBase64StagingEndToEndAndSnapshots(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x2a}
	pngDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	for _, submitPath := range []string{"/v1/videos", "/v1/video/generations"} {
		t.Run(submitPath, func(t *testing.T) {
			db := setupBGWHCMIntegrationTest(t)
			driver := seedBGWHCMRelayStoragePolicy(t, db, true)

			var submittedBody []byte
			var postCount atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost && r.URL.Path == "/api/portal/jobs" {
					postCount.Add(1)
					submittedBody, _ = io.ReadAll(r.Body)
					id := gjson.GetBytes(submittedBody, "id").String()
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_b64","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
					return
				}
				id := strings.TrimPrefix(r.URL.Path, "/api/portal/jobs/")
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"progress":100,"tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/done.mp4"}]}`, id)))
			}))
			t.Cleanup(upstream.Close)

			user, token, channel := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "wan-bgwhcm-test", upstream.URL, "bgw-key-b64")
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				DisableTaskPollingSleep: true,
				Base64Staging: &dto.Base64StagingSettings{
					Enabled:       true,
					StoragePolicy: model.StoragePolicyRelayMediaTemp,
					Models:        []string{"wan3.0-video-480p"},
				},
			})
			require.NoError(t, db.Save(channel).Error)

			// Exact client payload structure: model + prompt + messages + first_frame_image data URI.
			reqJSON := fmt.Sprintf(`{
				"model": "wan3.0-video-480p",
				"prompt": "一只橘猫在草地上奔跑",
				"messages": [{"role": "user", "content": "一只橘猫在草地上奔跑"}],
				"first_frame_image": %q
			}`, pngDataURI)
			c, w := newBGWHCMSubmitContext(t, submitPath, reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-480p")
			RelayTask(c)

			require.Equal(t, http.StatusOK, w.Code)
			assert.EqualValues(t, 1, postCount.Load())
			publicTaskID := gjson.GetBytes(w.Body.Bytes(), "id").String()
			require.NotEmpty(t, publicTaskID)

			// 1. Mock OSS received the decoded PNG object under bgwhcm prefix.
			assert.Equal(t, 1, driver.putCount)
			var stagedObj model.StorageObject
			require.NoError(t, db.Where("task_id = ?", publicTaskID).First(&stagedObj).Error)
			assert.Equal(t, model.StorageObjectStatusUploaded, stagedObj.Status)
			assert.Equal(t, model.StorageObjectPurposeRelayMediaTemp, stagedObj.Purpose)
			assert.Equal(t, "image/png", stagedObj.ContentType)
			assert.Contains(t, stagedObj.ObjectKey, "/bgwhcm/")
			assert.Equal(t, pngBytes, driver.objects[stagedObj.ObjectKey])

			// 2. Outbound request to BGWHCM has signed HTTPS URL, role:first, top-level prompt, and ZERO Base64/messages.
			assert.NotContains(t, string(submittedBody), "data:image/")
			assert.NotContains(t, string(submittedBody), "base64,")
			assert.False(t, gjson.GetBytes(submittedBody, "messages").Exists())
			assert.Equal(t, "一只橘猫在草地上奔跑", gjson.GetBytes(submittedBody, "prompt").String())
			assert.Equal(t, "480P", gjson.GetBytes(submittedBody, "resolution").String())
			assert.Equal(t, "image", gjson.GetBytes(submittedBody, "media.0.kind").String())
			assert.Equal(t, "first", gjson.GetBytes(submittedBody, "media.0.role").String())
			sentURL := gjson.GetBytes(submittedBody, "media.0.url").String()
			assert.True(t, strings.HasPrefix(sentURL, "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))
			assert.Contains(t, sentURL, "x-oss-signature=live-sig-1")

			// 3. Request snapshots retain authorized original (with Base64) and sanitized upstream (with masked signature/credential).
			snapResp := runTaskRequestBodyHandler(1, publicTaskID, GetTaskRequestSnapshots)
			require.Equal(t, http.StatusOK, snapResp.Code)
			var snapPayload struct {
				Success bool                       `json:"success"`
				Data    model.TaskRequestSnapshots `json:"data"`
			}
			require.NoError(t, common.DecodeJson(snapResp.Body, &snapPayload))
			assert.True(t, snapPayload.Success)
			assert.Equal(t, pngDataURI, gjson.GetBytes(snapPayload.Data.Original, "first_frame_image").String())
			assert.NotContains(t, string(snapPayload.Data.Upstream), "data:image/")
			assert.NotContains(t, string(snapPayload.Data.Upstream), "live-sig-1")
			assert.NotContains(t, string(snapPayload.Data.Upstream), "LTAI-live")
			assert.Contains(t, string(snapPayload.Data.Upstream), "x-oss-signature=%2A%2A%2Amasked%2A%2A%2A")
			assert.Contains(t, string(snapPayload.Data.Upstream), "x-oss-credential=%2A%2A%2Amasked%2A%2A%2A")

			// 4. Consume log records temporary media staging metrics.
			var consumeLog model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).First(&consumeLog).Error)
			var other map[string]any
			require.NoError(t, common.Unmarshal([]byte(consumeLog.Other), &other))
			assert.Equal(t, true, other["temporary_media_converted"])
			assert.Equal(t, float64(1), other["temporary_media_converted_count"])

			// 5. Polling completion schedules temporary OSS object cleanup.
			service.RunTaskPollingOnce(context.Background(), nil)
			require.NoError(t, db.First(&stagedObj, stagedObj.ID).Error)
			assert.Equal(t, model.StorageObjectStatusDeletePending, stagedObj.Status)
		})
	}
}

func TestBGWHCM_Base64StagingFailuresNeverDegradeOrFailoverToBackupAli(t *testing.T) {
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x33}
	pngDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	tests := []struct {
		name           string
		channelStaging bool
		policyEnabled  bool
		failOSSPut     bool
		body           string
		wantStatus     int
	}{
		{
			name:           "channel staging disabled returns 400 with zero upstream posts",
			channelStaging: false,
			policyEnabled:  true,
			body:           fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"一只橘猫","first_frame_image":%q}`, pngDataURI),
			wantStatus:     http.StatusBadRequest,
		},
		{
			name:           "storage policy disabled returns 503 and does not failover to Ali",
			channelStaging: true,
			policyEnabled:  false,
			body:           fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"一只橘猫","first_frame_image":%q}`, pngDataURI),
			wantStatus:     http.StatusServiceUnavailable,
		},
		{
			name:           "OSS upload failure returns 502 and does not failover to Ali",
			channelStaging: true,
			policyEnabled:  true,
			failOSSPut:     true,
			body:           fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"一只橘猫","first_frame_image":%q}`, pngDataURI),
			wantStatus:     http.StatusBadGateway,
		},
		{
			name:           "invalid first_frame_image field type returns 400 without text fallback",
			channelStaging: true,
			policyEnabled:  true,
			body:           `{"model":"wan3.0-video-480p","prompt":"一只橘猫","first_frame_image":12345}`,
			wantStatus:     http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := setupBGWHCMIntegrationTest(t)
			common.RetryTimes = 2
			driver := seedBGWHCMRelayStoragePolicy(t, db, tc.policyEnabled)
			driver.failPut = tc.failOSSPut

			var bgwPosts atomic.Int32
			var aliPosts atomic.Int32
			bgwServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				bgwPosts.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(bgwServer.Close)
			aliServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				aliPosts.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(aliServer.Close)

			const initialQuota = 5_000_000
			user, token, bgwCh := seedBGWHCMTestEntities(t, db, initialQuota, initialQuota, "wan-bgwhcm-test", bgwServer.URL, "bgw-key")
			if tc.channelStaging {
				bgwCh.SetOtherSettings(dto.ChannelOtherSettings{
					DisableTaskPollingSleep: true,
					Base64Staging:           &dto.Base64StagingSettings{Enabled: true},
				})
				require.NoError(t, db.Save(bgwCh).Error)
			} else {
				bgwCh.SetOtherSettings(dto.ChannelOtherSettings{
					DisableTaskPollingSleep: true,
					Base64Staging:           &dto.Base64StagingSettings{Enabled: false},
				})
				require.NoError(t, db.Save(bgwCh).Error)
			}

			aliBase := aliServer.URL
			aliCh := &model.Channel{
				Type:     constant.ChannelTypeAli,
				Name:     "ALI_BACKUP",
				Key:      "ali-key",
				BaseURL:  &aliBase,
				Models:   "wan3.0-video-480p",
				Group:    "wan-bgwhcm-test",
				Status:   common.ChannelStatusEnabled,
				Priority: common.GetPointer(int64(1)),
				Weight:   common.GetPointer(uint(10)),
			}
			require.NoError(t, db.Create(aliCh).Error)
			require.NoError(t, db.Create(&model.Ability{
				Group:     "wan-bgwhcm-test",
				Model:     "wan3.0-video-480p",
				ChannelId: aliCh.Id,
				Enabled:   true,
				Priority:  aliCh.Priority,
				Weight:    10,
			}).Error)

			c, w := newBGWHCMSubmitContext(t, "/v1/videos", tc.body, user, token, bgwCh, "wan-bgwhcm-test", "wan3.0-video-480p")
			RelayTask(c)

			assert.Equal(t, tc.wantStatus, w.Code)
			assert.Zero(t, bgwPosts.Load(), "BGWHCM must receive zero upstream requests on validation/staging failure")
			assert.Zero(t, aliPosts.Load(), "backup Ali channel must never receive failover traffic on BGWHCM staging failure")

			// BillingSession.Refund runs asynchronously via gopool.Go; wait for it to finish before closing in-memory SQLite.
			require.Eventually(t, func() bool {
				var reloadedUser model.User
				if err := db.First(&reloadedUser, user.Id).Error; err != nil {
					return false
				}
				return reloadedUser.Quota == initialQuota
			}, 2*time.Second, 10*time.Millisecond, "user quota must be intact or fully refunded")

			if tc.failOSSPut {
				var objects []model.StorageObject
				require.NoError(t, db.Find(&objects).Error)
				require.Len(t, objects, 1)
				assert.Equal(t, model.StorageObjectStatusDeletePending, objects[0].Status)
			}
		})
	}
}

func TestBGWHCM_PublicHTTPSFrameAliasesSkipOSSUpload(t *testing.T) {
	db := setupBGWHCMIntegrationTest(t)
	driver := seedBGWHCMRelayStoragePolicy(t, db, false)

	var submittedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		submittedBody, _ = io.ReadAll(r.Body)
		id := gjson.GetBytes(submittedBody, "id").String()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_pub","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
	}))
	t.Cleanup(upstream.Close)

	user, token, channel := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "wan-bgwhcm-test", upstream.URL, "bgw-key")
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		DisableTaskPollingSleep: true,
		Base64Staging:           &dto.Base64StagingSettings{Enabled: true},
	})
	require.NoError(t, db.Save(channel).Error)

	reqJSON := `{
		"model": "wan3.0-video-480p",
		"prompt": "一只橘猫在草地上奔跑",
		"first_frame_image": "https://media.example.com/start.png",
		"last_frame_image": "https://media.example.com/end.png"
	}`
	c, w := newBGWHCMSubmitContext(t, "/v1/video/generations", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-480p")
	RelayTask(c)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Zero(t, driver.putCount)
	assert.Equal(t, "first", gjson.GetBytes(submittedBody, "media.0.role").String())
	assert.Equal(t, "https://media.example.com/start.png", gjson.GetBytes(submittedBody, "media.0.url").String())
	assert.Equal(t, "last", gjson.GetBytes(submittedBody, "media.1.role").String())
	assert.Equal(t, "https://media.example.com/end.png", gjson.GetBytes(submittedBody, "media.1.url").String())

	var objCount int64
	require.NoError(t, db.Model(&model.StorageObject{}).Count(&objCount).Error)
	assert.Zero(t, objCount)
}

func TestBGWHCM_DefaultBase64StagingAndReferenceAudioIntegration(t *testing.T) {
	t.Run("BGWHCM channel without explicit base64_staging stages screenshot payload by default", func(t *testing.T) {
		db := setupBGWHCMIntegrationTest(t)
		driver := seedBGWHCMRelayStoragePolicy(t, db, true)
		pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x77}
		pngDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

		var submittedBody []byte
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			submittedBody, _ = io.ReadAll(r.Body)
			id := gjson.GetBytes(submittedBody, "id").String()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_default_b64","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
		}))
		t.Cleanup(upstream.Close)

		// seedBGWHCMTestEntities leaves Base64Staging unset (nil) — BGWHCM defaults to enabled.
		user, token, channel := seedBGWHCMTestEntities(t, db, 5_000_000, 5_000_000, "wan-bgwhcm-test", upstream.URL, "bgw-default-key")
		reqJSON := fmt.Sprintf(`{
			"model": "wan3.0-video-480p",
			"prompt": "一只橘猫在草地上奔跑",
			"messages": [{"role": "user", "content": "一只橘猫在草地上奔跑"}],
			"first_frame_image": %q
		}`, pngDataURI)
		c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-480p")
		RelayTask(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, 1, driver.putCount)
		assert.NotContains(t, string(submittedBody), "data:image/")
		assert.Equal(t, "first", gjson.GetBytes(submittedBody, "media.0.role").String())
		assert.True(t, strings.HasPrefix(gjson.GetBytes(submittedBody, "media.0.url").String(), "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))
	})

	t.Run("reference_audio and reference_image mix forwards kind=audio without role and keeps billing unchanged", func(t *testing.T) {
		db := setupBGWHCMIntegrationTest(t)
		driver := seedBGWHCMRelayStoragePolicy(t, db, false)

		var submittedBody []byte
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			submittedBody, _ = io.ReadAll(r.Body)
			id := gjson.GetBytes(submittedBody, "id").String()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"job_id":"j_ref_audio","status":"queued","tasks":[{"index":1,"status":"queued"}]}`, id)))
		}))
		t.Cleanup(upstream.Close)

		const initialQuota = 5_000_000
		expectedCharge := int(0.4 * common.QuotaPerUnit * 6 * 0.8)
		user, token, channel := seedBGWHCMTestEntities(t, db, initialQuota, initialQuota, "wan-bgwhcm-test", upstream.URL, "bgw-audio-key")
		reqJSON := `{
			"model": "wan3.0-video-720p",
			"parameters": {"duration": 6, "audio": false},
			"input": {
				"prompt": "音乐视频",
				"media": [
					{"type": "reference_image", "url": "https://media.example.com/ref.png"},
					{"type": "reference_audio", "url": "https://media.example.com/bgm.mp3"}
				]
			}
		}`
		c, w := newBGWHCMSubmitContext(t, "/v1/videos", reqJSON, user, token, channel, "wan-bgwhcm-test", "wan3.0-video-720p")
		RelayTask(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Zero(t, driver.putCount)
		assert.Equal(t, "image", gjson.GetBytes(submittedBody, "media.0.kind").String())
		assert.Equal(t, "ref", gjson.GetBytes(submittedBody, "media.0.role").String())
		assert.Equal(t, "audio", gjson.GetBytes(submittedBody, "media.1.kind").String())
		assert.False(t, gjson.GetBytes(submittedBody, "media.1.role").Exists())
		assert.Equal(t, "https://media.example.com/bgm.mp3", gjson.GetBytes(submittedBody, "media.1.url").String())
		assert.Equal(t, false, gjson.GetBytes(submittedBody, "audio").Bool())

		var reloadedUser model.User
		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, initialQuota-expectedCharge, reloadedUser.Quota)
	})
}
