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

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func happyWanRequest(t *testing.T, engine *gin.Engine, method, path, user, body string, want int) gjson.Result {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer fixture"+user)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-DashScope-Async", "enable")
	}
	engine.ServeHTTP(rec, req)
	require.Equal(t, want, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "private")
	data := gjson.Parse(rec.Body.String())
	if strings.HasSuffix(path, "/cancel") {
		assert.NotEmpty(t, data.Get("request_id").String())
		if want >= 400 {
			assert.NotEmpty(t, data.Get("code").String())
		}
	}
	return data
}

func TestHappyWanCancelAndRefund(t *testing.T) {
	for _, tc := range []struct{ name, submit, modelName, idField string }{
		{"native Ali", constant.DashScopeVideoPath, "happywan", "output.task_id"},
		{"native BGWHCM", constant.DashScopeVideoPath, "happywan-prime", "output.task_id"},
		{"generic BGWHCM", "/v1/video/generations", "happywan-prime", "id"},
		{"OpenAI Ali", "/v1/videos", "happywan", "id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cancels atomic.Int32
			const upstreamID = "jprivate-0001"
			cancelPath := "/api/v1/tasks/" + upstreamID + "/cancel"
			if tc.modelName == "happywan-prime" {
				cancelPath = "/api/portal/jobs/ds-private/cancel"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer upstream-fixture", r.Header.Get("Authorization"))
				switch r.Method + " " + r.URL.Path {
				case "POST " + constant.DashScopeVideoPath:
					fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":"PENDING"}}`, upstreamID)
				case "GET /api/v1/tasks/" + upstreamID:
					status := "PENDING"
					if cancels.Load() > 0 {
						status = "CANCELED"
					}
					fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":%q}}`, upstreamID, status)
				case "GET /api/portal/jobs":
					assert.Equal(t, "active", r.URL.Query().Get("status"))
					if r.URL.Query().Get("cursor") == "" {
						io.WriteString(w, `{"data":[{"id":"unrelated","job_id":"jother","copies":1,"status":"queued"}],"next":"second"}`)
						return
					}
					io.WriteString(w, `{"data":[{"id":"ds-private","job_id":"jprivate","copies":1,"status":"queued"}]}`)
				case "POST " + cancelPath:
					cancels.Add(1)
					if tc.modelName == "happywan-prime" {
						io.WriteString(w, `{"canceled":1,"job":{"status":"canceled","id":"ds-private","refunded":1.5}}`)
					} else {
						io.WriteString(w, `{"request_id":"private-request"}`)
					}
				default:
					t.Errorf("unexpected upstream call %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			engine := dashScopeTestRouter(t, server.URL)
			body := fmt.Sprintf(`{"model":%q,"input":{"prompt":"lake"},"parameters":{"duration":5,"resolution":"1080P"}}`, tc.modelName)
			if tc.submit == "/v1/videos" {
				body = `{"model":"happywan","prompt":"lake","seconds":"5","size":"1920x1080"}`
			}
			id := happyWanRequest(t, engine, "POST", tc.submit, "owner", body, 200).Get(tc.idField).String()
			require.NotEmpty(t, id)
			path := constant.DashScopeTasksPath + id
			var task model.Task
			require.NoError(t, model.DB.Where("task_id = ?", id).First(&task).Error)
			require.Positive(t, task.Quota)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", task.ChannelId).Update("key", "rotated-key").Error)
			happyWanRequest(t, engine, "POST", path+"/cancel", "other", "", 404)
			require.Zero(t, cancels.Load())
			happyWanRequest(t, engine, "POST", path+"/cancel", "owner", "", 200)
			var pending model.Task
			require.NoError(t, model.DB.First(&pending, task.ID).Error)
			assert.Equal(t, task.Quota, pending.Quota)
			if tc.submit == constant.DashScopeVideoPath {
				out := happyWanRequest(t, engine, "GET", path, "owner", "", 200)
				assert.Equal(t, "CANCELED", out.Get("output.task_status").String())
				assert.Equal(t, id, out.Get("output.task_id").String())
			}
			service.RunTaskPollingOnce(context.Background(), nil)
			happyWanRequest(t, engine, "POST", path+"/cancel", "owner", "", 200)
			assert.EqualValues(t, 1, cancels.Load())
			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusFailure, saved.Status)
			assert.Zero(t, saved.Quota)
			var user model.User
			require.NoError(t, model.DB.First(&user, task.UserId).Error)
			assert.Equal(t, 100000000, user.Quota)
			var token model.Token
			require.NoError(t, model.DB.First(&token, task.PrivateData.TokenId).Error)
			assert.Equal(t, 100000000, token.RemainQuota)
		})
	}
}

func TestHappyWanCancelRejections(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			if r.URL.Path == "/api/portal/jobs/ds-race/cancel" {
				io.WriteString(w, `{"canceled":0,"job":{"id":"ds-race","status":"running","refunded":0}}`)
				return
			}
			if r.URL.Path == "/api/v1/tasks/private-race/cancel" {
				w.WriteHeader(400)
				io.WriteString(w, `{"code":"UnsupportedOperation","message":"private"}`)
				return
			}
			io.WriteString(w, `{"code":"InternalError","request_id":"private"}`)
			return
		}
		if r.URL.Path == "/api/portal/jobs" {
			io.WriteString(w, `{"data":[
				{"id":"ds-running","job_id":"jrunning","copies":1,"status":"running","counts":{"running":1}},
				{"id":"ds-race","job_id":"jrace","copies":1,"status":"queued"},
				{"id":"wrong","job_id":"jprivate","copies":2,"status":"queued"},
				{"id":"conflict","job_id":"jprivate","task_id":"jprivate-0001","tasks":[{"task_id":"jother-0001"}],"status":"queued"}
			]}`)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, constant.DashScopeTasksPath)
		status := "PENDING"
		if id == "private-running" {
			status = "RUNNING"
		}
		fmt.Fprintf(w, `{"output":{"task_id":%q,"task_status":%q}}`, id, status)
	}))
	defer server.Close()
	engine := dashScopeTestRouter(t, server.URL)
	var owner model.User
	require.NoError(t, model.DB.Where("username = ?", "owner").First(&owner).Error)
	for _, tc := range []struct {
		id, name      string
		channel, want int
	}{
		{"private-running", "happywan", constant.ChannelTypeAli, 400},
		{"private-race", "happywan", constant.ChannelTypeAli, 400},
		{"private-failed", "happywan", constant.ChannelTypeAli, 502},
		{"jprivate-0001", "happywan-prime", constant.ChannelTypeBGWHCM, 502},
		{"jrunning-0001", "happywan-prime", constant.ChannelTypeBGWHCM, 400},
		{"jrace-0001", "happywan-prime", constant.ChannelTypeBGWHCM, 400},
		{"private-other", "wan3.0-video", constant.ChannelTypeAli, 404},
	} {
		var ch model.Channel
		require.NoError(t, model.DB.Where("type = ?", tc.channel).First(&ch).Error)
		task := model.Task{TaskID: model.GenerateTaskID(), UserId: owner.Id, ChannelId: ch.Id, Platform: constant.TaskPlatformDashScope,
			Status: model.TaskStatusQueued, Quota: 250, Properties: model.Properties{OriginModelName: tc.name},
			PrivateData: model.TaskPrivateData{Key: "original", UpstreamTaskID: tc.id}}
		require.NoError(t, model.DB.Create(&task).Error)
		reply := happyWanRequest(t, engine, "POST", constant.DashScopeTasksPath+task.TaskID+"/cancel", "owner", "", tc.want)
		if tc.want == 400 {
			assert.Equal(t, "UnsupportedOperation", reply.Get("code").String())
		}
		var saved model.Task
		require.NoError(t, model.DB.First(&saved, task.ID).Error)
		assert.EqualValues(t, model.TaskStatusQueued, saved.Status)
		assert.Equal(t, 250, saved.Quota)
	}
	assert.EqualValues(t, 3, posts.Load())
}
