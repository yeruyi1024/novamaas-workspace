package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestTaskModel2DtoReportsRequestBodyWithoutIncludingItInListPayload(t *testing.T) {
	task := &model.Task{
		Properties: model.Properties{
			Input:       "legacy-input",
			RequestBody: json.RawMessage(`{"prompt":"private prompt"}`),
			RequestMetrics: &hosttypes.TaskRequestMetrics{
				RequestBodyBytes:            128,
				UpstreamRequestMilliseconds: 240,
				TotalMilliseconds:           260,
				Attempts:                    1,
			},
		},
	}

	result := TaskModel2Dto(task)

	assert.True(t, result.RequestBodyAvailable)
	properties, ok := result.Properties.(model.Properties)
	require.True(t, ok)
	assert.Empty(t, properties.RequestBody)
	assert.Equal(t, "legacy-input", properties.Input)
	require.NotNil(t, result.RequestMetrics)
	assert.Equal(t, int64(128), result.RequestMetrics.RequestBodyBytes)
	assert.Equal(t, int64(240), result.RequestMetrics.UpstreamRequestMilliseconds)
}

func TestTaskModel2DtoDisplaysRequestedModelWithUpstreamFallback(t *testing.T) {
	task := &model.Task{Properties: model.Properties{OriginModelName: "requested-model", UpstreamModelName: "provider-model"}}
	assert.Equal(t, "requested-model", TaskModel2Dto(task).ModelName)
	task.Properties.OriginModelName = ""
	assert.Equal(t, "provider-model", TaskModel2Dto(task).ModelName)
}

func TestVideoFetchByIDAllowsAdministratorTaskLogLookup(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	require.NoError(t, db.Create(&model.Task{
		TaskID:   "task_other_user",
		UserId:   41,
		Platform: "54",
		Status:   model.TaskStatusSuccess,
	}).Error)

	adminContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	adminContext.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_other_user", nil)
	adminContext.Params = gin.Params{{Key: "task_id", Value: "task_other_user"}}
	adminContext.Set("id", 99)
	adminContext.Set("role", common.RoleAdminUser)
	body, taskErr := videoFetchByIDRespBodyBuilder(adminContext)
	require.Nil(t, taskErr)
	assert.Equal(t, "task_other_user", gjson.GetBytes(body, "data.task_id").String())

	userContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	userContext.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_other_user", nil)
	userContext.Params = gin.Params{{Key: "task_id", Value: "task_other_user"}}
	userContext.Set("id", 99)
	body, taskErr = videoFetchByIDRespBodyBuilder(userContext)
	assert.Nil(t, body)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)
}

func TestVideoFetchByIDRefreshesAliTaskFromUpstream(t *testing.T) {
	var receivedAuthorization string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuthorization = r.Header.Get("Authorization")
		assert.Equal(t, "/api/v1/tasks/upstream-ali-task", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":{"task_id":"upstream-ali-task","task_status":"SUCCEEDED","video_url":"https://cdn.example.com/ali.mp4"},"request_id":"request-ali"}`))
	}))
	t.Cleanup(upstream.Close)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.AssetWebhookEndpoint{}, &model.AssetWebhookDelivery{}, &model.Channel{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	baseURL := upstream.URL
	channel := &model.Channel{
		Type:    constant.ChannelTypeAli,
		Name:    "ali-video",
		Key:     "current-channel-key",
		BaseURL: &baseURL,
		Status:  common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(channel).Error)
	task := &model.Task{
		TaskID:    "task_public_ali",
		UserId:    7,
		Platform:  "17",
		ChannelId: channel.Id,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			Key:            "submission-key",
			UpstreamTaskID: "upstream-ali-task",
		},
		Data: json.RawMessage(`{"output":{"task_status":"RUNNING"}}`),
	}
	require.NoError(t, db.Create(task).Error)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_public_ali", nil)
	ctx.Params = gin.Params{{Key: "task_id", Value: "task_public_ali"}}
	ctx.Set("id", 7)
	body, taskErr := videoFetchByIDRespBodyBuilder(ctx)

	require.Nil(t, taskErr)
	assert.Equal(t, "Bearer submission-key", receivedAuthorization)
	assert.Equal(t, "succeeded", gjson.GetBytes(body, "data.status").String())
	assert.Equal(t, "https://cdn.example.com/ali.mp4", gjson.GetBytes(body, "data.url").String())
	assert.JSONEq(t, `{"duration":null,"input_video_duration":null,"output_video_duration":null,"video_count":null,"SR":null,"fps":null,"ratio":null}`, gjson.GetBytes(body, "data.usage").Raw)

	var reloaded model.Task
	require.NoError(t, db.First(&reloaded, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), reloaded.Status, "the polling service must retain ownership of terminal settlement")
}

func TestTokenFacingTaskDtoReplacesUpstreamIDInStoredData(t *testing.T) {
	task := &model.Task{
		TaskID:      "task_public_id",
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-id"},
		Data:        []byte(`{"id":"upstream-id","task_id":"upstream-id","other":"keep","nested":{"id":"upstream-id"}}`),
	}

	result := TokenFacingTaskDto(task)

	assert.Equal(t, "task_public_id", gjson.GetBytes(result.Data, "id").String())
	assert.Equal(t, "task_public_id", gjson.GetBytes(result.Data, "task_id").String())
	assert.Equal(t, "keep", gjson.GetBytes(result.Data, "other").String())
	assert.Equal(t, "upstream-id", gjson.GetBytes(result.Data, "nested.id").String())
	assert.Equal(t, "task_public_id", result.TaskID)
	assert.Contains(t, string(task.Data), `"id":"upstream-id"`)
}

func TestTokenFacingTaskDtoLeavesUnrelatedAndLegacyDataUntouched(t *testing.T) {
	legacy := &model.Task{TaskID: "legacy-id", Data: []byte(`{"id":"legacy-id","status":"ok"}`)}
	assert.JSONEq(t, `{"id":"legacy-id","status":"ok"}`, string(TokenFacingTaskDto(legacy).Data))

	other := &model.Task{
		TaskID:      "task_public_id",
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-id"},
		Data:        []byte(`{"id":"something-else","status":"ok"}`),
	}
	assert.JSONEq(t, `{"id":"something-else","status":"ok"}`, string(TokenFacingTaskDto(other).Data))
}

func TestTokenFacingKlingTaskDtoKeepsOnlyTheRequestedTask(t *testing.T) {
	task := &model.Task{
		TaskID:      "task_public_id",
		Platform:    constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeKling)),
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-id"},
		Data:        []byte(`{"data":[{"id":"other-task","url":"https://cdn.example/other.mp4"},{"id":"upstream-id","status":"succeeded"}]}`),
	}

	assert.JSONEq(t, `{"data":[{"id":"task_public_id","status":"succeeded"}]}`, string(TokenFacingTaskDto(task).Data))
	task.PrivateData.UpstreamTaskID = "missing-task"
	assert.JSONEq(t, `{"data":[]}`, string(TokenFacingTaskDto(task).Data))
}

func TestVideoFetchByIDBGWHCMGenericAndOpenAIVideoResponses(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	platform := constant.TaskPlatform("62")
	require.NoError(t, db.Create(&model.Task{
		TaskID:     "task_bgw_ok",
		UserId:     12,
		Platform:   platform,
		Status:     model.TaskStatusSuccess,
		Progress:   "100%",
		CreatedAt:  1700000000,
		FinishTime: 1700000090,
		Properties: model.Properties{OriginModelName: "wan3.0-video-720p"},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "task_bgw_ok",
			ResultURL:      "https://media.example.com/clip.mp4",
			BillingContext: &model.TaskBillingContext{VideoBilling: &model.VideoPerSecondBillingContext{
				ActualResolution: "720P", ActualOutputSeconds: 2.042, HasInputVideo: true,
				ActualInputVideoSeconds: 3, ActualInputSource: "probed_input_media",
			}},
		},
		Data: json.RawMessage(`{"id":"task_bgw_ok","status":"succeeded","progress":100,"video_url":"https://media.example.com/clip.mp4"}`),
	}).Error)

	require.NoError(t, db.Create(&model.Task{
		TaskID:     "task_bgw_fail",
		UserId:     12,
		Platform:   platform,
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		FailReason: "参考图片无法读取",
		CreatedAt:  1700000000,
		FinishTime: 1700000040,
		Properties: model.Properties{OriginModelName: "wan3.0-video-720p"},
		Data:       json.RawMessage(`{"id":"task_bgw_fail","status":"failed","error":"参考图片无法读取"}`),
	}).Error)

	// 1. /v1/video/generations/:task_id returns both data.url and data.result_url with simplified status.
	genCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	genCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_bgw_ok", nil)
	genCtx.Request.RequestURI = "/v1/video/generations/task_bgw_ok"
	genCtx.Params = gin.Params{{Key: "task_id", Value: "task_bgw_ok"}}
	genCtx.Set("id", 12)
	body, taskErr := videoFetchByIDRespBodyBuilder(genCtx)
	require.Nil(t, taskErr)
	assert.Equal(t, "success", gjson.GetBytes(body, "code").String())
	assert.Equal(t, "task_bgw_ok", gjson.GetBytes(body, "data.task_id").String())
	assert.Equal(t, "succeeded", gjson.GetBytes(body, "data.status").String())
	assert.Equal(t, "https://media.example.com/clip.mp4", gjson.GetBytes(body, "data.url").String())
	assert.Equal(t, "https://media.example.com/clip.mp4", gjson.GetBytes(body, "data.result_url").String())
	assert.Equal(t, "wan3.0-video-720p", gjson.GetBytes(body, "data.model_name").String())
	assert.True(t, gjson.GetBytes(body, "data.error").Type == gjson.Null)
	assert.JSONEq(t, `{"duration":5.042,"input_video_duration":3,"output_video_duration":2.042,"video_count":1,"SR":720,"fps":null,"ratio":null}`, gjson.GetBytes(body, "data.usage").Raw)

	// 2. /v1/videos/:task_id returns OpenAI video object with metadata.url.
	oaiCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	oaiCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/task_bgw_ok", nil)
	oaiCtx.Request.RequestURI = "/v1/videos/task_bgw_ok"
	oaiCtx.Params = gin.Params{{Key: "task_id", Value: "task_bgw_ok"}}
	oaiCtx.Set("id", 12)
	oaiBody, taskErr := videoFetchByIDRespBodyBuilder(oaiCtx)
	require.Nil(t, taskErr)
	assert.Equal(t, "task_bgw_ok", gjson.GetBytes(oaiBody, "id").String())
	assert.Equal(t, "completed", gjson.GetBytes(oaiBody, "status").String())
	assert.Equal(t, "wan3.0-video-720p", gjson.GetBytes(oaiBody, "model").String())
	assert.Equal(t, int64(1700000090), gjson.GetBytes(oaiBody, "completed_at").Int())
	assert.Equal(t, "https://media.example.com/clip.mp4", gjson.GetBytes(oaiBody, "metadata.url").String())
	assert.Equal(t, "2.042", gjson.GetBytes(oaiBody, "seconds").String())
	assert.False(t, gjson.GetBytes(oaiBody, "usage").Exists())

	// 3. Failed task exposes error reason and never leaks FailReason as url/result_url.
	failGenCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	failGenCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_bgw_fail", nil)
	failGenCtx.Request.RequestURI = "/v1/video/generations/task_bgw_fail"
	failGenCtx.Params = gin.Params{{Key: "task_id", Value: "task_bgw_fail"}}
	failGenCtx.Set("id", 12)
	failBody, taskErr := videoFetchByIDRespBodyBuilder(failGenCtx)
	require.Nil(t, taskErr)
	assert.Equal(t, "failed", gjson.GetBytes(failBody, "data.status").String())
	assert.Equal(t, "参考图片无法读取", gjson.GetBytes(failBody, "data.error").String())
	assert.Empty(t, gjson.GetBytes(failBody, "data.url").String())
	assert.Empty(t, gjson.GetBytes(failBody, "data.result_url").String())
	assert.Equal(t, "null", gjson.GetBytes(failBody, "data.usage").Raw)

	// 4. Cross-user lookup denied.
	otherCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	otherCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_bgw_ok", nil)
	otherCtx.Request.RequestURI = "/v1/video/generations/task_bgw_ok"
	otherCtx.Params = gin.Params{{Key: "task_id", Value: "task_bgw_ok"}}
	otherCtx.Set("id", 99)
	_, taskErr = videoFetchByIDRespBodyBuilder(otherCtx)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)
}

func TestVideoQueryReturnsAliUsageFromLiveAndStoredResults(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	service.InitHttpClient()

	const live = `{"model":"happywan","request_id":"vendor-private-request","output":{"task_id":"vendor-live","task_status":"SUCCEEDED","video_url":"https://media.example.com/live.mp4"},"usage":{"duration":2,"input_video_duration":0,"output_video_duration":2,"fps":24,"ratio":"16:9","SR":480,"video_count":1,"balance":200}}`
	const stored = `{"output":{"task_status":"SUCCEEDED","video_url":"https://media.example.com/stored.mp4"},"usage":{"duration":5.25,"input_video_duration":3,"output_video_duration":2.25,"fps":"24","ratio":"1:1","SR":720,"video_count":1}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tasks/vendor-live" {
			http.NotFound(w, r) // The stored task's upstream query has expired.
			return
		}
		_, _ = w.Write([]byte(live))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	ch := model.Channel{Type: constant.ChannelTypeAli, Name: "ali", Key: "fixture-key", BaseURL: &baseURL}
	require.NoError(t, db.Create(&ch).Error)

	for _, tc := range []struct {
		id, upstreamID string
		state          model.TaskStatus
		data           string
		usage, seconds string
	}{
		{
			id: "task_happywan_live", upstreamID: "vendor-live", state: model.TaskStatusInProgress,
			data:  `{"output":{"task_status":"RUNNING"}}`,
			usage: `{"duration":2,"input_video_duration":0,"output_video_duration":2,"fps":24,"ratio":"16:9","SR":480,"video_count":1}`, seconds: "2",
		},
		{
			id: "task_happywan_stored", upstreamID: "vendor-expired", state: model.TaskStatusSuccess,
			data:  stored,
			usage: `{"duration":5.25,"input_video_duration":3,"output_video_duration":2.25,"fps":24,"ratio":"1:1","SR":720,"video_count":1}`, seconds: "2.25",
		},
	} {
		t.Run(tc.id, func(t *testing.T) {
			require.NoError(t, db.Create(&model.Task{
				TaskID: tc.id, UserId: 12, ChannelId: ch.Id, Status: tc.state,
				Progress: "30%", CreatedAt: 1700000000, UpdatedAt: 1700000100,
				Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAli)),
				Data:     json.RawMessage(tc.data), Properties: model.Properties{OriginModelName: "happywan-480p"},
				PrivateData: model.TaskPrivateData{UpstreamTaskID: tc.upstreamID, Key: "fixture-key"},
			}).Error)
			for _, route := range []string{"/v1/video/generations/", "/v1/videos/"} {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodGet, route+tc.id, nil)
				c.Params = gin.Params{{Key: "task_id", Value: tc.id}}
				c.Set("id", 12)
				body, taskErr := videoFetchByIDRespBodyBuilder(c)
				require.Nil(t, taskErr)
				if route == "/v1/videos/" {
					assert.False(t, gjson.GetBytes(body, "usage").Exists())
					assert.Equal(t, tc.seconds, gjson.GetBytes(body, "seconds").String())
					assert.Equal(t, tc.id, gjson.GetBytes(body, "id").String())
					assert.EqualValues(t, 30, gjson.GetBytes(body, "progress").Int())
					assert.EqualValues(t, 1700000100, gjson.GetBytes(body, "completed_at").Int())
					assert.NotEmpty(t, gjson.GetBytes(body, "metadata.url").String())
				} else {
					assert.JSONEq(t, tc.usage, gjson.GetBytes(body, "data.usage").Raw)
					assert.Equal(t, tc.id, gjson.GetBytes(body, "data.task_id").String())
					assert.Equal(t, "happywan-480p", gjson.GetBytes(body, "data.model_name").String())
					assert.Equal(t, "30%", gjson.GetBytes(body, "data.progress").String())
					if tc.state == model.TaskStatusInProgress {
						assert.Equal(t, "succeeded", gjson.GetBytes(body, "data.status").String())
						assert.Equal(t, "https://media.example.com/live.mp4", gjson.GetBytes(body, "data.url").String())
						assert.Equal(t, gjson.GetBytes(body, "data.url").String(), gjson.GetBytes(body, "data.result_url").String())
					} else {
						assert.Equal(t, string(model.TaskStatusSuccess), gjson.GetBytes(body, "data.status").String())
						assert.EqualValues(t, ch.Id, gjson.GetBytes(body, "data.channel_id").Int())
						assert.Equal(t, "SUCCEEDED", gjson.GetBytes(body, "data.data.output.task_status").String())
					}
				}
			}
			var row model.Task
			require.NoError(t, db.Where("task_id = ?", tc.id).First(&row).Error)
			assert.Equal(t, tc.state, row.Status, "user query must not bypass settlement on a newly completed task")
		})
	}
}
