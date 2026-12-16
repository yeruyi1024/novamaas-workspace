package bgwhcm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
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
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func init() { gin.SetMode(gin.TestMode) }

func newJSONContext(t *testing.T, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	return c, w
}

func newTestRelayInfo(baseURL, apiKey string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:    constant.ChannelTypeBGWHCM,
			ChannelBaseUrl: baseURL,
			ApiKey:         apiKey,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_example_720p"},
	}
}

func TestValidateAndBuildRequest(t *testing.T) {
	t.Run("A00 tiered sample", func(t *testing.T) {
		c, _ := newJSONContext(t, "/v1/videos", `{
			"model": "wan3.0-video-720p",
			"parameters": {"resolution": "720P", "duration": 15, "ratio": "9:16"},
			"input": {"prompt": "夕阳下的海滩"}
		}`)
		info := newTestRelayInfo("https://www.bgwhcm.com/", "key")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionTextGenerate, info.Action)
		assert.Equal(t, map[string]float64{"seconds": 15}, a.EstimateBilling(c, info))

		urlStr, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, "https://www.bgwhcm.com/api/portal/jobs", urlStr)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, _ := io.ReadAll(reader)
		var sent JobRequest
		require.NoError(t, common.Unmarshal(raw, &sent))
		assert.Equal(t, "task_example_720p", sent.ID)
		assert.Equal(t, 1, sent.Copies)
		assert.Equal(t, "720P", sent.Resolution)
		assert.Equal(t, "9:16", sent.Ratio)
		assert.Equal(t, 15, sent.Duration)
		require.NotNil(t, sent.Moderation)
		assert.True(t, *sent.Moderation)
		assert.False(t, gjson.GetBytes(raw, "prompt_extend").Exists())
		assert.False(t, gjson.GetBytes(raw, "watermark").Exists())
	})

	t.Run("equivalent forms, zero values, and size derivation", func(t *testing.T) {
		cases := []struct {
			name      string
			body      string
			wantRes   string
			wantRatio string
			wantDur   int
			wantAudio *bool
			wantSeed  *int
		}{
			{
				name:      "flat with string false audio and seed 0",
				body:      `{"model":"wan3.0-video-720p","prompt":"p","audio":"false","seed":0,"duration":6,"ratio":"16:9"}`,
				wantRes:   "720P",
				wantRatio: "16:9",
				wantDur:   6,
				wantAudio: ptr(false),
				wantSeed:  ptr(0),
			},
			{
				name:      "metadata overrides parameters and flat",
				body:      `{"model":"wan3.0-video-720p","prompt":"flat","duration":5,"parameters":{"duration":10,"ratio":"16:9"},"metadata":{"parameters":{"duration":15,"ratio":"9:16"}}}`,
				wantRes:   "720P",
				wantRatio: "9:16",
				wantDur:   15,
			},
			{
				name:      "480p pixel size derives special 16:9 ratio",
				body:      `{"model":"wan3.0-video-480p","prompt":"p","size":"832*480"}`,
				wantRes:   "480P",
				wantRatio: "16:9",
				wantDur:   5,
			},
			{
				name:      "1080p omits resolution and defaults ratio to adaptive",
				body:      `{"model":"wan3.0-video-1080p","input":{"prompt":"p"}}`,
				wantRes:   "1080P",
				wantRatio: "adaptive",
				wantDur:   5,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newJSONContext(t, "/v1/video/generations", tc.body)
				info := newTestRelayInfo("https://www.bgwhcm.com", "key")
				a := &TaskAdaptor{}
				a.Init(info)
				require.Nil(t, a.ValidateRequestAndSetAction(c, info))
				assert.Equal(t, map[string]float64{"seconds": float64(tc.wantDur)}, a.EstimateBilling(c, info))
				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				var sent JobRequest
				raw, _ := io.ReadAll(reader)
				require.NoError(t, common.Unmarshal(raw, &sent))
				assert.Equal(t, tc.wantRes, sent.Resolution)
				assert.Equal(t, tc.wantRatio, sent.Ratio)
				assert.Equal(t, tc.wantDur, sent.Duration)
				assert.Equal(t, tc.wantAudio, sent.Audio)
				assert.Equal(t, tc.wantSeed, sent.Seed)
			})
		}
	})

	t.Run("channel ParamOverride updates billed duration without mutating BodyStorage", func(t *testing.T) {
		origBody := `{"model":"wan3.0-video-720p","input":{"prompt":"hello"},"parameters":{"duration":5}}`
		c, _ := newJSONContext(t, "/v1/videos", origBody)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		info.ParamOverride = map[string]any{"parameters": map[string]any{"duration": 15}}
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, map[string]float64{"seconds": 15}, a.EstimateBilling(c, info))
		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		stored, _ := storage.Bytes()
		assert.JSONEq(t, origBody, string(stored))

		// Attempt to upgrade resolution via override is rejected.
		c2, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-480p","input":{"prompt":"hi"}}`)
		info2 := newTestRelayInfo("https://www.bgwhcm.com", "key")
		info2.ParamOverride = map[string]any{"parameters": map[string]any{"resolution": "1080P"}}
		a2 := &TaskAdaptor{}
		a2.Init(info2)
		taskErr := a2.ValidateRequestAndSetAction(c2, info2)
		require.NotNil(t, taskErr)
		assert.Equal(t, "resolution_tier_mismatch", taskErr.Code)
	})

	t.Run("first/last frames vs reference_image preserve role and order", func(t *testing.T) {
		urlA, urlB := "https://media.example.com/a.jpg", "https://media.example.com/b.jpg"

		c1, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"`+urlA+`"},{"type":"last_frame","url":"`+urlB+`"}]}}`)
		info1 := newTestRelayInfo("https://www.bgwhcm.com", "key")
		a1 := &TaskAdaptor{}
		a1.Init(info1)
		require.Nil(t, a1.ValidateRequestAndSetAction(c1, info1))
		assert.Equal(t, constant.TaskActionFirstTailGenerate, info1.Action)
		raw1, _ := io.ReadAll(mustReader(t, a1, c1, info1))
		var sent1 JobRequest
		require.NoError(t, common.Unmarshal(raw1, &sent1))
		assert.Equal(t, []Media{{Kind: "image", Role: "first", URL: urlA}, {Kind: "image", Role: "last", URL: urlB}}, sent1.Media)

		c2, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_image","url":"`+urlA+`"},{"type":"reference_image","url":"`+urlB+`"},{"type":"reference_image","url":"`+urlA+`"}]}}`)
		info2 := newTestRelayInfo("https://www.bgwhcm.com", "key")
		a2 := &TaskAdaptor{}
		a2.Init(info2)
		require.Nil(t, a2.ValidateRequestAndSetAction(c2, info2))
		assert.Equal(t, constant.TaskActionReferenceGenerate, info2.Action)
		raw2, _ := io.ReadAll(mustReader(t, a2, c2, info2))
		var sent2 JobRequest
		require.NoError(t, common.Unmarshal(raw2, &sent2))
		assert.Equal(t, []Media{{Kind: "image", Role: "ref", URL: urlA}, {Kind: "image", Role: "ref", URL: urlB}, {Kind: "image", Role: "ref", URL: urlA}}, sent2.Media)
	})
}

func TestRejectsUnsupportedModelsParamsAndMedia(t *testing.T) {
	tooManyRefs := make([]map[string]string, 11)
	for i := range tooManyRefs {
		tooManyRefs[i] = map[string]string{"type": "reference_image", "url": "https://media.example.com/r.jpg"}
	}
	tooManyRefsJSON, _ := common.Marshal(tooManyRefs)

	cases := []struct {
		name        string
		body        string
		contentType string
		action      string
		wantContain string
	}{
		{"unknown prime model", `{"model":"wan3.0-video-prime-1440p","input":{"prompt":"p"}}`, "", "", "not supported"},
		{"unconfigured bare wan3 model", `{"model":"wan3.0-video","input":{"prompt":"p"}}`, "", "", "add it to the channel models"},
		{"tier mismatch resolution", `{"model":"wan3.0-video-480p","input":{"prompt":"p"},"parameters":{"resolution":"1080P"}}`, "", "", "conflicts"},
		{"tier mismatch size", `{"model":"wan3.0-video-480p","prompt":"p","size":"1920*1080"}`, "", "", "conflicts"},
		{"batch copies > 1", `{"model":"wan3.0-video-720p","input":{"prompt":"p"},"parameters":{"copies":2}}`, "", "", "copies/n must be 1"},
		{"batch n > 1", `{"model":"wan3.0-video-720p","prompt":"p","n":2}`, "", "", "copies/n must be 1"},
		{"auto duration -1", `{"model":"wan3.0-video-720p","input":{"prompt":"p"},"parameters":{"duration":-1}}`, "", "", "between 2 and 30"},
		{"duration float", `{"model":"wan3.0-video-720p","input":{"prompt":"p"},"parameters":{"duration":5.5}}`, "", "", "integer"},
		{"prompt_extend", `{"model":"wan3.0-video-720p","input":{"prompt":"p"},"parameters":{"prompt_extend":true}}`, "", "", "prompt_extend"},
		{"watermark", `{"model":"wan3.0-video-720p","input":{"prompt":"p"},"parameters":{"watermark":false}}`, "", "", "watermark"},
		{"reference_video private URL", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_video","url":"http://127.0.0.1/v.mp4"}]}}`, "", "", "private or local"},
		{"reference_audio MIME mismatch", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"data:video/mp4;base64,AAAA"}]}}`, "", "", "audio media"},
		{"file and link", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"file","url":"https://media.example.com/a.pdf"},{"type":"link","url":"https://media.example.com/p"}]}}`, "", "", "mutually exclusive"},
		{"duplicate document", `{"model":"wan3.0-video-720p","input":{"media":[{"type":"file","url":"https://media.example.com/a.pdf"},{"type":"file","url":"https://media.example.com/b.pdf"}]}}`, "", "", "only one file or link"},
		{"document forbids disabling prompt rewrite", `{"model":"wan3.0-video-720p","input":{"media":[{"type":"file","url":"https://media.example.com/a.pdf"}]},"parameters":{"prompt_extend":false}}`, "", "", "require prompt_extend=true"},
		{"webpage and first frame", `{"model":"wan3.0-video-720p","input":{"media":[{"type":"link","url":"https://media.example.com/p"},{"type":"first_frame","url":"https://media.example.com/a.jpg"}]}}`, "", "", "cannot be combined"},
		{"private document URL", `{"model":"wan3.0-video-720p","input":{"media":[{"type":"file","url":"http://127.0.0.1/a.pdf"}]}}`, "", "", "private or local"},
		{"first + ref mixed", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"https://media.example.com/a.jpg"},{"type":"reference_image","url":"https://media.example.com/b.jpg"}]}}`, "", "", "cannot be combined"},
		{"first + ref audio mixed", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"https://media.example.com/a.jpg"},{"type":"reference_audio","url":"https://media.example.com/a.mp3"}]}}`, "", "", "cannot be combined"},
		{"last without first", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"last_frame","url":"https://media.example.com/b.jpg"}]}}`, "", "", "last_frame requires first_frame"},
		{"too many refs", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":` + string(tooManyRefsJSON) + `}}`, "", "", "at most 10"},
		{"legacy images > 2", `{"model":"wan3.0-video-720p","prompt":"p","images":["https://media.example.com/1.jpg","https://media.example.com/2.jpg","https://media.example.com/3.jpg"]}`, "", "", "reference_image"},
		{"oss URI", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"oss://bucket/a.png"}]}}`, "", "", "oss://"},
		{"asset URI", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_image","url":"asset://id"}]}}`, "", "", "asset://"},
		{"private IP", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"http://169.254.169.254/latest"}]}}`, "", "", "private or local"},
		{"localhost", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"http://localhost:8080/a.png"}]}}`, "", "", "publicly accessible"},
		{"URL credentials", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"https://u:p@media.example.com/a.png"}]}}`, "", "", "credentials"},
		{"empty prompt & media", `{"model":"wan3.0-video-720p","input":{"prompt":"   "}}`, "", "", "prompt or media is required"},
		{"prompt > 20000 runes", `{"model":"wan3.0-video-720p","input":{"prompt":"` + strings.Repeat("画", 20001) + `"}}`, "", "", "20000"},
		{"multipart", `--b--`, "multipart/form-data; boundary=b", "", "multipart"},
		{"remix action", `{"model":"wan3.0-video-720p","prompt":"p"}`, "", constant.TaskActionRemix, "remix"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newJSONContext(t, "/v1/videos", tc.body)
			if tc.contentType != "" {
				c.Request.Header.Set("Content-Type", tc.contentType)
			}
			info := newTestRelayInfo("https://www.bgwhcm.com", "key")
			info.Action = tc.action
			a := &TaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Contains(t, taskErr.Message, tc.wantContain)
		})
	}
}

func TestSubmitRecoveryAndErrorSanitization(t *testing.T) {
	t.Run("409 adopts on matching full=1 probe and rejects on prompt mismatch", func(t *testing.T) {
		var probeQuery, probeAuth string
		replyPrompt := "same prompt"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			probeQuery, probeAuth = r.URL.RawQuery, r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"task_example_720p","job_id":"j1","status":"queued","copies":1,"prompt":"` + replyPrompt + `","resolution":"720P","ratio":"9:16","duration":15,"balance":500,"tasks":[{"index":1,"status":"queued"}]}`))
		}))
		t.Cleanup(server.Close)

		c, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-720p","input":{"prompt":"same prompt"},"parameters":{"resolution":"720P","duration":15,"ratio":"9:16"}}`)
		info := newTestRelayInfo(server.URL, "orig-key")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		id, data, status, pending, err := a.HandleSubmitResult(c, &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(`{}`))}, nil, info)
		require.Nil(t, err)
		assert.False(t, pending)
		assert.Equal(t, "task_example_720p", id)
		assert.Equal(t, model.TaskStatus(model.TaskStatusQueued), status)
		assert.Equal(t, "full=1", probeQuery)
		assert.Equal(t, "Bearer orig-key", probeAuth)
		assert.NotContains(t, string(data), "balance")

		replyPrompt = "someone else's prompt"
		_, _, _, pending, err = a.HandleSubmitResult(c, &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(`{}`))}, nil, info)
		require.NotNil(t, err)
		assert.False(t, pending)
		assert.True(t, err.SkipRetry)
		assert.True(t, err.LocalError)
		assert.Equal(t, http.StatusConflict, err.StatusCode)
	})

	t.Run("timeout recovers on GET 200 and enters pending reconcile on GET 404", func(t *testing.T) {
		var getCount atomic.Int32
		var found atomic.Bool
		found.Store(true)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			getCount.Add(1)
			if !found.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":"task_example_720p","job_id":"j1","status":"queued","tasks":[{"index":1,"status":"queued"}]}`))
		}))
		t.Cleanup(server.Close)

		c, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-720p","input":{"prompt":"ok"}}`)
		info := newTestRelayInfo(server.URL, "orig-key")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		id, _, status, pending, err := a.HandleSubmitResult(c, nil, context.DeadlineExceeded, info)
		require.Nil(t, err)
		assert.False(t, pending)
		assert.Equal(t, "task_example_720p", id)
		assert.Equal(t, model.TaskStatus(model.TaskStatusQueued), status)
		assert.EqualValues(t, 1, getCount.Load())

		found.Store(false)
		_, _, status, pending, err = a.HandleSubmitResult(c, nil, context.DeadlineExceeded, info)
		require.NotNil(t, err)
		assert.True(t, pending)
		assert.True(t, err.SkipRetry)
		assert.Equal(t, http.StatusGatewayTimeout, err.StatusCode)
		assert.Equal(t, "submit_status_unknown", err.Code)
		assert.Equal(t, model.TaskStatus(model.TaskStatusSubmitted), status)
	})

	t.Run("402 maps to 503 without balance leak, 429 with job_id maps to 502, WriteSubmitResponse stays non-terminal", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
		t.Cleanup(server.Close)

		c, w := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-720p","input":{"prompt":"ok"}}`)
		info := newTestRelayInfo(server.URL, "orig-key")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		_, _, _, pending, err := a.HandleSubmitResult(c, &http.Response{
			StatusCode: http.StatusPaymentRequired,
			Body:       io.NopCloser(strings.NewReader(`{"error":"insufficient balance: 3.25 points"}`)),
		}, nil, info)
		require.NotNil(t, err)
		assert.False(t, pending)
		assert.Equal(t, http.StatusServiceUnavailable, err.StatusCode)
		assert.NotContains(t, strings.ToLower(err.Message), "balance")
		assert.NotContains(t, err.Message, "3.25")

		_, _, _, pending, err = a.HandleSubmitResult(c, &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Body:       io.NopCloser(strings.NewReader(`{"job_id":"j_rate"}`)),
		}, nil, info)
		require.NotNil(t, err)
		assert.True(t, pending)
		assert.True(t, err.SkipRetry)
		assert.Equal(t, http.StatusBadGateway, err.StatusCode)
		assert.Equal(t, "submit_status_unknown", err.Code)

		a.WriteSubmitResponse(c, info, []byte(`{"id":"task_example_720p","status":"succeeded","progress":100}`))
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, dto.VideoStatusQueued, gjson.GetBytes(w.Body.Bytes(), "status").String())
	})
}

func TestParseTaskResultAndOpenAIConversion(t *testing.T) {
	a := &TaskAdaptor{}

	res, err := a.ParseTaskResult([]byte(`{"id":"task_1","progress":100,"tasks":[{"index":1,"status":"running","progress":100}]}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusInProgress, res.Status)
	assert.Equal(t, "99%", res.Progress)

	res, err = a.ParseTaskResult([]byte(`{"id":"task_1","balance":123,"tasks":[{"index":1,"status":"succeeded","seconds":15,"gen_seconds":98.4,"video_url":"https://media.example.com/clip.mp4"}]}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, res.Status)
	assert.Equal(t, "https://media.example.com/clip.mp4", res.Url)

	res, err = a.ParseTaskResult([]byte(`{"id":"task_1","tasks":[{"index":1,"status":"succeeded","download_url":"/api/portal/tasks/t_01/video"}]}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, res.Status)
	assert.Empty(t, res.Url)

	res, err = a.ParseTaskResult([]byte(`{"id":"task_1","tasks":[{"index":1,"status":"failed","error":"参考图片无法读取"}]}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, res.Status)
	assert.Equal(t, "参考图片无法读取", res.Reason)

	for _, bad := range []string{
		``, `not-json`,
		`{"id":"task_1","status":"partial","tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/a.mp4"}]}`,
		`{"id":"task_1","tasks":[{"index":1,"status":"succeeded","video_url":"https://media.example.com/a.mp4"},{"index":2,"status":"failed"}]}`,
		`{"id":"task_1","status":"succeeded","tasks":[]}`,
		`{"id":"task_1","tasks":[{"index":1,"status":"succeeded"}]}`,
		`{"id":"task_1","tasks":[{"index":1,"status":"succeeded","download_url":"https://evil.example.com/steal"}]}`,
		`{"id":"task_1","tasks":[{"index":1,"status":"weird_state"}]}`,
	} {
		_, err := a.ParseTaskResult([]byte(bad))
		require.Error(t, err, "expected error for: %s", bad)
	}

	rawOAI, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID: "task_failed_1", Status: model.TaskStatusFailure, Progress: "100%",
		FailReason: "参考图片无法读取", CreatedAt: 1700000000, FinishTime: 1700000050,
		Properties: model.Properties{OriginModelName: "wan3.0-video-720p"},
		Data:       json.RawMessage(`{"id":"task_failed_1","status":"failed","error_code":"invalid_media","error":"参考图片无法读取"}`),
	})
	require.NoError(t, err)
	assert.Equal(t, dto.VideoStatusFailed, gjson.GetBytes(rawOAI, "status").String())
	assert.Equal(t, int64(1700000050), gjson.GetBytes(rawOAI, "completed_at").Int())
	assert.Equal(t, "参考图片无法读取", gjson.GetBytes(rawOAI, "error.message").String())
	assert.Empty(t, gjson.GetBytes(rawOAI, "metadata.url").String())

	_, err = a.FetchTask("https://www.bgwhcm.com", "key", map[string]any{"task_id": "../other"}, "")
	require.Error(t, err)
}

func ptr[T any](v T) *T { return &v }

func mustReader(t *testing.T, a *TaskAdaptor, c *gin.Context, info *relaycommon.RelayInfo) io.Reader {
	t.Helper()
	r, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	return r
}

type bgwhcmMockStorageDriver struct {
	objects     map[string][]byte
	putCount    int
	failPut     bool
	presignURL  string
	failPresign bool
}

func newBGWHCMMockStorageDriver() *bgwhcmMockStorageDriver {
	return &bgwhcmMockStorageDriver{objects: make(map[string][]byte)}
}

func (d *bgwhcmMockStorageDriver) PutObject(_ context.Context, objectKey, _ string, _ int64, body io.Reader) (string, error) {
	d.putCount++
	if d.failPut {
		return "", errors.New("mock oss upload failed")
	}
	payload, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	d.objects[objectKey] = payload
	return fmt.Sprintf("etag-%d", d.putCount), nil
}

func (d *bgwhcmMockStorageDriver) GetObject(_ context.Context, objectKey string) (io.ReadCloser, error) {
	payload, ok := d.objects[objectKey]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

func (d *bgwhcmMockStorageDriver) PresignGet(_ context.Context, objectKey string, ttl time.Duration, _ ...storageService.ObjectGetOptions) (string, error) {
	if d.failPresign {
		return "", errors.New("mock presign failed")
	}
	if d.presignURL != "" {
		return d.presignURL, nil
	}
	return fmt.Sprintf("https://oss-mock.example.com/%s?x-oss-credential=LTAI-secret/20261208/cn-hangzhou/oss/aliyun_v4_request&x-oss-signature=sig-%d&x-oss-expires=%d",
		strings.TrimLeft(objectKey, "/"), d.putCount, int64(ttl/time.Second)), nil
}

func (d *bgwhcmMockStorageDriver) DeleteObject(_ context.Context, objectKey string) error {
	delete(d.objects, objectKey)
	return nil
}

func setupBGWHCMStorageTestEnv(t *testing.T, policyEnabled bool) (*gorm.DB, *bgwhcmMockStorageDriver) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.StorageProfile{},
		&model.StorageCredential{},
		&model.StoragePolicy{},
		&model.StorageObject{},
	))
	previousDB := model.DB
	previousDBType := common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	driver := newBGWHCMMockStorageDriver()
	restoreDriver := storageService.SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (storageService.ObjectDriver, error) {
		return driver, nil
	})
	t.Cleanup(func() {
		restoreDriver()
		model.DB = previousDB
		common.SetMainDatabaseType(previousDBType)
	})

	profile := &model.StorageProfile{
		Name:         "bgwhcm-test-oss",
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
	policy.Enabled = policyEnabled
	require.NoError(t, db.Create(policy).Error)
	return db, driver
}

func testPNGDataURI(tag byte) string {
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, tag}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

func newDisabledStagingRelayInfo() *relaycommon.RelayInfo {
	info := newTestRelayInfo("https://www.bgwhcm.com", "key")
	info.UserId = 19
	info.RequestId = "req-bgwhcm-disabled"
	info.ChannelMeta.ChannelOtherSettings = dto.ChannelOtherSettings{
		Base64Staging: &dto.Base64StagingSettings{Enabled: false},
	}
	return info
}

func newStagingRelayInfo(models ...string) *relaycommon.RelayInfo {
	info := newTestRelayInfo("https://www.bgwhcm.com", "key")
	info.UserId = 19
	info.RequestId = "req-bgwhcm-staging"
	info.ChannelMeta.ChannelOtherSettings = dto.ChannelOtherSettings{
		Base64Staging: &dto.Base64StagingSettings{
			Enabled:       true,
			StoragePolicy: model.StoragePolicyRelayMediaTemp,
			Models:        models,
		},
	}
	return info
}

func TestTopLevelFrameAliasesPriorityAndValidation(t *testing.T) {
	t.Run("first_frame_image and last_frame_image HTTPS with messages ignored", func(t *testing.T) {
		body := `{
			"model": "wan3.0-video-480p",
			"prompt": "一只橘猫在草地上奔跑",
			"messages": [{"role": "user", "content": "should not override prompt"}],
			"first_frame_image": "https://media.example.com/first.png",
			"last_frame_image": "https://media.example.com/last.png"
		}`
		for _, path := range []string{"/v1/videos", "/v1/video/generations"} {
			t.Run(path, func(t *testing.T) {
				c, _ := newJSONContext(t, path, body)
				info := newTestRelayInfo("https://www.bgwhcm.com", "key")
				a := &TaskAdaptor{}
				a.Init(info)

				require.Nil(t, a.ValidateRequestAndSetAction(c, info))
				assert.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)
				raw, err := io.ReadAll(mustReader(t, a, c, info))
				require.NoError(t, err)
				var sent JobRequest
				require.NoError(t, common.Unmarshal(raw, &sent))
				assert.Equal(t, "一只橘猫在草地上奔跑", sent.Prompt)
				assert.Equal(t, "480P", sent.Resolution)
				assert.Equal(t, []Media{
					{Kind: "image", Role: "first", URL: "https://media.example.com/first.png"},
					{Kind: "image", Role: "last", URL: "https://media.example.com/last.png"},
				}, sent.Media)
				assert.False(t, gjson.GetBytes(raw, "messages").Exists())
			})
		}
	})

	t.Run("explicit input.media takes priority over top-level aliases without duplicate media or upload", func(t *testing.T) {
		_, driver := setupBGWHCMStorageTestEnv(t, true)
		body := fmt.Sprintf(`{
			"model": "wan3.0-video-480p",
			"prompt": "一只橘猫在草地上奔跑",
			"input": {"media": [{"type": "first_frame", "url": "https://media.example.com/official.png"}]},
			"first_frame_image": %q,
			"last_frame_image": "https://media.example.com/unused-last.png"
		}`, testPNGDataURI(1))
		c, _ := newJSONContext(t, "/v1/videos", body)
		info := newStagingRelayInfo()
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionGenerate, info.Action)
		raw, err := io.ReadAll(mustReader(t, a, c, info))
		require.NoError(t, err)
		var sent JobRequest
		require.NoError(t, common.Unmarshal(raw, &sent))
		assert.Equal(t, []Media{{Kind: "image", Role: "first", URL: "https://media.example.com/official.png"}}, sent.Media)
		assert.Zero(t, driver.putCount, "unused alias Base64 must not trigger OSS upload when explicit input.media wins")
	})

	t.Run("non-conflicting image plus last_frame_image maps cleanly to first and last", func(t *testing.T) {
		body := `{
			"model": "wan3.0-video-480p",
			"prompt": "p",
			"image": "https://media.example.com/first.png",
			"last_frame_image": "https://media.example.com/last.png"
		}`
		c, _ := newJSONContext(t, "/v1/videos", body)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)
		raw, _ := io.ReadAll(mustReader(t, a, c, info))
		var sent JobRequest
		require.NoError(t, common.Unmarshal(raw, &sent))
		assert.Equal(t, []Media{
			{Kind: "image", Role: "first", URL: "https://media.example.com/first.png"},
			{Kind: "image", Role: "last", URL: "https://media.example.com/last.png"},
		}, sent.Media)
	})

	t.Run("rejects invalid alias types, conflicts, messages-only, and disabled staging without text fallback", func(t *testing.T) {
		pngURI := testPNGDataURI(2)
		cases := []struct {
			name        string
			body        string
			info        *relaycommon.RelayInfo
			wantContain string
		}{
			{"first_frame_image number", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":123}`, newStagingRelayInfo(), "first_frame_image must be a string"},
			{"first_frame_image object", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":{"url":"https://media.example.com/a.png"}}`, newStagingRelayInfo(), "first_frame_image must be a string"},
			{"first_frame_image array", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":["https://media.example.com/a.png"]}`, newStagingRelayInfo(), "first_frame_image must be a string"},
			{"first_frame_image null", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":null}`, newStagingRelayInfo(), "first_frame_image must be a non-empty string"},
			{"first_frame_image empty", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"   "}`, newStagingRelayInfo(), "first_frame_image must not be empty"},
			{"last_frame_image number", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"https://media.example.com/a.png","last_frame_image":false}`, newStagingRelayInfo(), "last_frame_image must be a string"},
			{"last_frame_image empty", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"https://media.example.com/a.png","last_frame_image":""}`, newStagingRelayInfo(), "last_frame_image must not be empty"},
			{"invalid alias even with explicit input.media", `{"model":"wan3.0-video-480p","prompt":"p","input":{"media":[{"type":"first_frame","url":"https://media.example.com/a.png"}]},"first_frame_image":123}`, newStagingRelayInfo(), "first_frame_image must be a string"},
			{"last_frame_image alone", `{"model":"wan3.0-video-480p","prompt":"p","last_frame_image":"https://media.example.com/b.png"}`, newStagingRelayInfo(), "last_frame requires first_frame"},
			{"conflict first_frame_image with image", `{"model":"wan3.0-video-480p","prompt":"p","image":"https://media.example.com/a.png","first_frame_image":"https://media.example.com/b.png"}`, newStagingRelayInfo(), "conflicting first-frame inputs"},
			{"conflict first_frame_image with images", `{"model":"wan3.0-video-480p","prompt":"p","images":["https://media.example.com/a.png"],"first_frame_image":"https://media.example.com/b.png"}`, newStagingRelayInfo(), "conflicting first-frame inputs"},
			{"conflict first_frame_image with input.first_frame_url", `{"model":"wan3.0-video-480p","prompt":"p","input":{"first_frame_url":"https://media.example.com/a.png"},"first_frame_image":"https://media.example.com/b.png"}`, newStagingRelayInfo(), "conflicting first-frame inputs"},
			{"conflict first_frame_image with input.img_url", `{"model":"wan3.0-video-480p","prompt":"p","input":{"img_url":"https://media.example.com/a.png"},"first_frame_image":"https://media.example.com/b.png"}`, newStagingRelayInfo(), "conflicting first-frame inputs"},
			{"conflict last_frame_image with images[1]", `{"model":"wan3.0-video-480p","prompt":"p","images":["https://media.example.com/a.png","https://media.example.com/b.png"],"last_frame_image":"https://media.example.com/c.png"}`, newStagingRelayInfo(), "conflicting last-frame inputs"},
			{"conflict last_frame_image with input.last_frame_url", `{"model":"wan3.0-video-480p","prompt":"p","input":{"first_frame_url":"https://media.example.com/a.png","last_frame_url":"https://media.example.com/b.png"},"last_frame_image":"https://media.example.com/c.png"}`, newStagingRelayInfo(), "conflicting last-frame inputs"},
			{"messages alone without prompt or media", `{"model":"wan3.0-video-480p","messages":[{"role":"user","content":"一只橘猫在草地上奔跑"}]}`, newStagingRelayInfo(), "prompt or media is required"},
			{"data URI when channel staging explicitly disabled", fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":%q}`, pngURI), newDisabledStagingRelayInfo(), "base64/data URI"},
			{"data URI when model not in staging allowlist", fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":%q}`, pngURI), newStagingRelayInfo("wan3.0-video-720p"), "base64/data URI"},
			{"non-image data URI when staging enabled", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"data:video/mp4;base64,AAAA"}`, newStagingRelayInfo(), "image media"},
			{"non-base64 data URI when staging enabled", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"data:image/png,raw"}`, newStagingRelayInfo(), "base64 encoding"},
			{"empty data URI payload", `{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":"data:image/png;base64,"}`, newStagingRelayInfo(), "must not be empty"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newJSONContext(t, "/v1/videos", tc.body)
				a := &TaskAdaptor{}
				a.Init(tc.info)
				taskErr := a.ValidateRequestAndSetAction(c, tc.info)
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Contains(t, taskErr.Message, tc.wantContain)
				assert.Nil(t, a.jobRequest)
			})
		}
	})
}

func TestBase64StagingMaterializationAndSnapshotSanitization(t *testing.T) {
	t.Run("exact screenshot payload stages PNG to mock OSS, sends signed URL, masks snapshot, and strips raw Base64", func(t *testing.T) {
		db, driver := setupBGWHCMStorageTestEnv(t, true)
		pngURI := testPNGDataURI(9)
		body := fmt.Sprintf(`{
			"model": "wan3.0-video-480p",
			"prompt": "一只橘猫在草地上奔跑",
			"messages": [{"role": "user", "content": "一只橘猫在草地上奔跑"}],
			"first_frame_image": %q
		}`, pngURI)
		c, _ := newJSONContext(t, "/v1/videos", body)
		info := newStagingRelayInfo("wan3.0-video-480p")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionGenerate, info.Action)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound, err := io.ReadAll(reader)
		require.NoError(t, err)

		assert.Equal(t, 1, driver.putCount)
		assert.NotContains(t, string(outbound), "data:image/")
		assert.NotContains(t, string(outbound), "base64,")
		assert.False(t, gjson.GetBytes(outbound, "messages").Exists())

		var sent JobRequest
		require.NoError(t, common.Unmarshal(outbound, &sent))
		assert.Equal(t, "一只橘猫在草地上奔跑", sent.Prompt)
		assert.Equal(t, "480P", sent.Resolution)
		require.Len(t, sent.Media, 1)
		assert.Equal(t, "image", sent.Media[0].Kind)
		assert.Equal(t, "first", sent.Media[0].Role)
		assert.True(t, strings.HasPrefix(sent.Media[0].URL, "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))
		assert.Contains(t, sent.Media[0].URL, "x-oss-signature=sig-1")
		assert.Contains(t, sent.Media[0].URL, "LTAI-secret")

		assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted))
		assert.Equal(t, 1, common.GetContextKeyInt(c, constant.ContextKeyTemporaryMediaConvertedCount))

		snapshot := common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody)
		assert.NotContains(t, snapshot, "data:image/")
		assert.NotContains(t, snapshot, "LTAI-secret")
		assert.NotContains(t, snapshot, "sig-1")
		assert.Contains(t, snapshot, "x-oss-signature=%2A%2A%2Amasked%2A%2A%2A")
		assert.Contains(t, snapshot, "x-oss-credential=%2A%2A%2Amasked%2A%2A%2A")

		var obj model.StorageObject
		require.NoError(t, db.Where("task_id = ?", info.PublicTaskID).First(&obj).Error)
		assert.Equal(t, model.StorageObjectStatusUploaded, obj.Status)
		assert.Contains(t, obj.ObjectKey, "/bgwhcm/")
	})

	t.Run("official input.media reference_image and legacy image/images data URIs map to ref/first/last signed URLs", func(t *testing.T) {
		_, driver := setupBGWHCMStorageTestEnv(t, true)
		png1, png2 := testPNGDataURI(11), testPNGDataURI(12)

		// Official input.media with reference_image data URIs
		cRef, _ := newJSONContext(t, "/v1/videos", fmt.Sprintf(`{
			"model": "wan3.0-video-720p",
			"input": {
				"prompt": "ref test",
				"media": [
					{"type": "reference_image", "url": %q},
					{"type": "reference_image", "url": %q}
				]
			}
		}`, png1, png2))
		infoRef := newStagingRelayInfo()
		aRef := &TaskAdaptor{}
		aRef.Init(infoRef)
		require.Nil(t, aRef.ValidateRequestAndSetAction(cRef, infoRef))
		assert.Equal(t, constant.TaskActionReferenceGenerate, infoRef.Action)
		rawRef, err := io.ReadAll(mustReader(t, aRef, cRef, infoRef))
		require.NoError(t, err)
		var sentRef JobRequest
		require.NoError(t, common.Unmarshal(rawRef, &sentRef))
		require.Len(t, sentRef.Media, 2)
		assert.Equal(t, "ref", sentRef.Media[0].Role)
		assert.Equal(t, "ref", sentRef.Media[1].Role)
		assert.NotContains(t, string(rawRef), "data:image/")
		assert.Equal(t, 2, driver.putCount)

		// Legacy images[0..1] data URIs
		cLegacy, _ := newJSONContext(t, "/v1/video/generations", fmt.Sprintf(`{
			"model": "wan3.0-video-720p",
			"prompt": "legacy images test",
			"images": [%q, %q]
		}`, png1, png2))
		infoLegacy := newStagingRelayInfo()
		infoLegacy.PublicTaskID = "task_legacy_images"
		aLegacy := &TaskAdaptor{}
		aLegacy.Init(infoLegacy)
		require.Nil(t, aLegacy.ValidateRequestAndSetAction(cLegacy, infoLegacy))
		assert.Equal(t, constant.TaskActionFirstTailGenerate, infoLegacy.Action)
		rawLegacy, err := io.ReadAll(mustReader(t, aLegacy, cLegacy, infoLegacy))
		require.NoError(t, err)
		var sentLegacy JobRequest
		require.NoError(t, common.Unmarshal(rawLegacy, &sentLegacy))
		require.Len(t, sentLegacy.Media, 2)
		assert.Equal(t, "first", sentLegacy.Media[0].Role)
		assert.Equal(t, "last", sentLegacy.Media[1].Role)
		assert.NotContains(t, string(rawLegacy), "data:image/")
	})

	t.Run("public HTTPS URL skips staging upload completely", func(t *testing.T) {
		_, driver := setupBGWHCMStorageTestEnv(t, false)
		c, _ := newJSONContext(t, "/v1/videos", `{"model":"wan3.0-video-480p","prompt":"cat","first_frame_image":"https://media.example.com/cat.png"}`)
		info := newStagingRelayInfo()
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		raw, err := io.ReadAll(mustReader(t, a, c, info))
		require.NoError(t, err)
		assert.Zero(t, driver.putCount)
		assert.False(t, common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted))
		assert.Equal(t, "https://media.example.com/cat.png", gjson.GetBytes(raw, "media.0.url").String())
	})

	t.Run("storage disabled, upload failure, and invalid signed URL return non-retryable errors", func(t *testing.T) {
		pngURI := testPNGDataURI(15)

		// 1. Storage policy disabled -> 503
		_, _ = setupBGWHCMStorageTestEnv(t, false)
		cOff, _ := newJSONContext(t, "/v1/videos", fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":%q}`, pngURI))
		infoOff := newStagingRelayInfo()
		aOff := &TaskAdaptor{}
		aOff.Init(infoOff)
		require.Nil(t, aOff.ValidateRequestAndSetAction(cOff, infoOff))
		_, err := aOff.BuildRequestBody(cOff, infoOff)
		require.Error(t, err)
		var statusErr interface{ HTTPStatusCode() int }
		require.ErrorAs(t, err, &statusErr)
		assert.Equal(t, http.StatusServiceUnavailable, statusErr.HTTPStatusCode())
		var noRetry interface{ ShouldSkipRetry() bool }
		require.ErrorAs(t, err, &noRetry)
		assert.True(t, noRetry.ShouldSkipRetry())

		// 2. OSS PutObject failure -> 502
		_, driverFail := setupBGWHCMStorageTestEnv(t, true)
		driverFail.failPut = true
		cFail, _ := newJSONContext(t, "/v1/videos", fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":%q}`, pngURI))
		infoFail := newStagingRelayInfo()
		aFail := &TaskAdaptor{}
		aFail.Init(infoFail)
		require.Nil(t, aFail.ValidateRequestAndSetAction(cFail, infoFail))
		_, err = aFail.BuildRequestBody(cFail, infoFail)
		require.Error(t, err)
		require.ErrorAs(t, err, &statusErr)
		assert.Equal(t, http.StatusBadGateway, statusErr.HTTPStatusCode())
		require.ErrorAs(t, err, &noRetry)
		assert.True(t, noRetry.ShouldSkipRetry())

		// 3. Invalid/non-public signed URL returned by driver -> blocked before send
		_, driverBadURL := setupBGWHCMStorageTestEnv(t, true)
		driverBadURL.presignURL = "http://127.0.0.1:9000/private.png"
		cBadURL, _ := newJSONContext(t, "/v1/videos", fmt.Sprintf(`{"model":"wan3.0-video-480p","prompt":"p","first_frame_image":%q}`, pngURI))
		infoBadURL := newStagingRelayInfo()
		aBadURL := &TaskAdaptor{}
		aBadURL.Init(infoBadURL)
		require.Nil(t, aBadURL.ValidateRequestAndSetAction(cBadURL, infoBadURL))
		_, err = aBadURL.BuildRequestBody(cBadURL, infoBadURL)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "outbound media[0]")
	})

	t.Run("default BGWHCM channel (nil Base64Staging) stages screenshot payload automatically", func(t *testing.T) {
		_, driver := setupBGWHCMStorageTestEnv(t, true)
		pngURI := testPNGDataURI(21)
		body := fmt.Sprintf(`{
			"model": "wan3.0-video-480p",
			"prompt": "一只橘猫在草地上奔跑",
			"messages": [{"role": "user", "content": "一只橘猫在草地上奔跑"}],
			"first_frame_image": %q
		}`, pngURI)
		c, _ := newJSONContext(t, "/v1/videos", body)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		info.UserId = 19
		info.RequestId = "req-bgwhcm-default-staging"
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionGenerate, info.Action)
		raw, err := io.ReadAll(mustReader(t, a, c, info))
		require.NoError(t, err)
		assert.Equal(t, 1, driver.putCount)
		assert.NotContains(t, string(raw), "data:image/")
		assert.Equal(t, "first", gjson.GetBytes(raw, "media.0.role").String())
		assert.True(t, strings.HasPrefix(gjson.GetBytes(raw, "media.0.url").String(), "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))
	})
}

func TestDocumentAndWebpageModesKeepReferenceOrder(t *testing.T) {
	for _, tc := range []struct {
		kind string
		url  string
	}{
		{kind: "file", url: "https://media.example.com/guide.pdf"},
		{kind: "link", url: "https://media.example.com/guide"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			body := fmt.Sprintf(`{"model":"wan3.0-video-480p","input":{"media":[
				{"type":"reference_image","url":"https://media.example.com/photo.jpg"},
				{"type":%q,"url":%q},
				{"type":"reference_audio","url":"https://media.example.com/voice.wav"}
			]},"parameters":{"duration":2,"prompt_extend":true}}`, tc.kind, tc.url)
			c, _ := newJSONContext(t, "/v1/video/generations", body)
			info := newTestRelayInfo("https://www.bgwhcm.com", "key")
			a := &TaskAdaptor{}
			a.Init(info)

			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
			assert.Equal(t, map[string]float64{"seconds": 2}, a.EstimateBilling(c, info))
			raw, err := io.ReadAll(mustReader(t, a, c, info))
			require.NoError(t, err)
			var sent JobRequest
			require.NoError(t, common.Unmarshal(raw, &sent))
			assert.Equal(t, []Media{
				{Kind: "image", Role: "ref", URL: "https://media.example.com/photo.jpg"},
				{Kind: tc.kind, URL: tc.url},
				{Kind: "audio", URL: "https://media.example.com/voice.wav"},
			}, sent.Media)
			assert.False(t, gjson.GetBytes(raw, "prompt_extend").Exists())
		})
	}
}

func TestReferenceAudioMappingOrderLimitsAndConflicts(t *testing.T) {
	t.Run("standalone reference_audio and input.audio_url fallback omit role and preserve output audio flag", func(t *testing.T) {
		cases := []struct {
			name      string
			body      string
			wantURLs  []string
			wantAudio *bool
		}{
			{
				name:      "official input.media reference_audio alone with output audio=false",
				body:      `{"model":"wan3.0-video-720p","input":{"prompt":"配音镜头","media":[{"type":"reference_audio","url":"https://media.example.com/voice.mp3"}]},"parameters":{"audio":false,"duration":6}}`,
				wantURLs:  []string{"https://media.example.com/voice.mp3"},
				wantAudio: ptr(false),
			},
			{
				name:     "input.audio_url fallback when input.media omitted",
				body:     `{"model":"wan3.0-video-720p","input":{"prompt":"配音镜头","audio_url":"https://media.example.com/fallback.wav"}}`,
				wantURLs: []string{"https://media.example.com/fallback.wav"},
			},
			{
				name: "maximum 5 reference_audio items allowed",
				body: `{"model":"wan3.0-video-720p","input":{"media":[
					{"type":"reference_audio","url":"https://media.example.com/1.mp3"},
					{"type":"reference_audio","url":"https://media.example.com/2.mp3"},
					{"type":"reference_audio","url":"https://media.example.com/3.mp3"},
					{"type":"reference_audio","url":"https://media.example.com/4.mp3"},
					{"type":"reference_audio","url":"https://media.example.com/5.mp3"}
				]}}`,
				wantURLs: []string{
					"https://media.example.com/1.mp3",
					"https://media.example.com/2.mp3",
					"https://media.example.com/3.mp3",
					"https://media.example.com/4.mp3",
					"https://media.example.com/5.mp3",
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newJSONContext(t, "/v1/videos", tc.body)
				info := newTestRelayInfo("https://www.bgwhcm.com", "key")
				a := &TaskAdaptor{}
				a.Init(info)

				require.Nil(t, a.ValidateRequestAndSetAction(c, info))
				assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
				raw, err := io.ReadAll(mustReader(t, a, c, info))
				require.NoError(t, err)
				var sent JobRequest
				require.NoError(t, common.Unmarshal(raw, &sent))
				assert.Equal(t, tc.wantAudio, sent.Audio)
				require.Len(t, sent.Media, len(tc.wantURLs))
				for i, wantURL := range tc.wantURLs {
					assert.Equal(t, "audio", sent.Media[i].Kind)
					assert.Empty(t, sent.Media[i].Role)
					assert.Equal(t, wantURL, sent.Media[i].URL)
					assert.False(t, gjson.GetBytes(raw, fmt.Sprintf("media.%d.role", i)).Exists(), "audio item must omit role key in JSON")
				}
			})
		}
	})

	t.Run("reference_audio mixed with reference_image preserves exact order and stages only image Base64", func(t *testing.T) {
		_, driver := setupBGWHCMStorageTestEnv(t, true)
		pngURI := testPNGDataURI(31)
		body := fmt.Sprintf(`{
			"model": "wan3.0-video-1080p",
			"input": {
				"prompt": "人物随背景音乐自然表演",
				"media": [
					{"type": "reference_image", "url": %q},
					{"type": "reference_audio", "url": "https://media.example.com/bgm.mp3"},
					{"type": "reference_image", "url": "https://media.example.com/ref2.png"},
					{"type": "reference_audio", "url": "https://media.example.com/voice.wav"}
				]
			}
		}`, pngURI)
		c, _ := newJSONContext(t, "/v1/videos", body)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		info.UserId = 19
		info.RequestId = "req-mix-audio"
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
		raw, err := io.ReadAll(mustReader(t, a, c, info))
		require.NoError(t, err)
		assert.Equal(t, 1, driver.putCount, "only image Base64 triggers OSS upload; audio URLs are untouched")
		assert.NotContains(t, string(raw), "data:image/")

		var sent JobRequest
		require.NoError(t, common.Unmarshal(raw, &sent))
		require.Len(t, sent.Media, 4)
		assert.Equal(t, "image", sent.Media[0].Kind)
		assert.Equal(t, "ref", sent.Media[0].Role)
		assert.True(t, strings.HasPrefix(sent.Media[0].URL, "https://oss-mock.example.com/temporary/relay-media/bgwhcm/"))

		assert.Equal(t, Media{Kind: "audio", URL: "https://media.example.com/bgm.mp3"}, sent.Media[1])
		assert.False(t, gjson.GetBytes(raw, "media.1.role").Exists())

		assert.Equal(t, Media{Kind: "image", Role: "ref", URL: "https://media.example.com/ref2.png"}, sent.Media[2])

		assert.Equal(t, Media{Kind: "audio", URL: "https://media.example.com/voice.wav"}, sent.Media[3])
		assert.False(t, gjson.GetBytes(raw, "media.3.role").Exists())
	})

	t.Run("rejects >5 reference_audio, first/last conflicts, and non-public schemes", func(t *testing.T) {
		sixAudios := make([]map[string]string, 6)
		for i := range sixAudios {
			sixAudios[i] = map[string]string{"type": "reference_audio", "url": fmt.Sprintf("https://media.example.com/%d.mp3", i+1)}
		}
		sixAudiosJSON, _ := common.Marshal(sixAudios)

		cases := []struct {
			name        string
			body        string
			wantContain string
		}{
			{"more than 5 reference_audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":` + string(sixAudiosJSON) + `}}`, "at most 5"},
			{"first_frame + reference_audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"https://media.example.com/a.png"},{"type":"reference_audio","url":"https://media.example.com/a.mp3"}]}}`, "cannot be combined"},
			{"first_frame + last_frame + reference_audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"first_frame","url":"https://media.example.com/a.png"},{"type":"last_frame","url":"https://media.example.com/b.png"},{"type":"reference_audio","url":"https://media.example.com/a.mp3"}]}}`, "cannot be combined"},
			{"first_frame_image + input.audio_url conflict", `{"model":"wan3.0-video-720p","prompt":"p","first_frame_image":"https://media.example.com/a.png","input":{"audio_url":"https://media.example.com/a.mp3"}}`, "cannot be combined"},
			{"image + input.audio_url conflict", `{"model":"wan3.0-video-720p","prompt":"p","image":"https://media.example.com/a.png","input":{"audio_url":"https://media.example.com/a.mp3"}}`, "cannot be combined"},
			{"oss scheme audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"oss://bucket/a.mp3"}]}}`, "oss://"},
			{"asset scheme audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"asset://audio-1"}]}}`, "asset://"},
			{"ftp scheme audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"ftp://media.example.com/a.mp3"}]}}`, "http or https"},
			{"localhost audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"http://localhost:8080/a.mp3"}]}}`, "publicly accessible"},
			{"private IP audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"http://10.0.0.1/a.mp3"}]}}`, "private or local"},
			{"URL credentials audio", `{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_audio","url":"https://u:p@media.example.com/a.mp3"}]}}`, "credentials"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newJSONContext(t, "/v1/videos", tc.body)
				info := newTestRelayInfo("https://www.bgwhcm.com", "key")
				a := &TaskAdaptor{}
				a.Init(info)
				taskErr := a.ValidateRequestAndSetAction(c, info)
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Contains(t, taskErr.Message, tc.wantContain)
				assert.Nil(t, a.jobRequest)
			})
		}
	})
}

func TestBGWHCMVideoPerSecondBillingAndAliases(t *testing.T) {
	t.Run("public alias mapped to wan3.0-video-720p is accepted and estimated", func(t *testing.T) {
		c, _ := newJSONContext(t, "/v1/videos", `{"model":"happywan-720p","input":{"prompt":"a dog"},"parameters":{"duration":8}}`)
		c.Set("model_mapping", `{"happywan-720p":"wan3.0-video-720p"}`)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		snapshot := &billing_setting.VideoPricingSnapshot{
			ModelName: "happywan-720p",
			Rates: map[string]billing_setting.VideoPerSecondRate{
				"720P": {OutputPricePerSecond: 0.12, InputVideoPricePerSecond: 0.04},
			},
		}
		est, taskErr := a.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.Nil(t, taskErr)
		assert.Equal(t, "720P", est.SentResolution)
		assert.InDelta(t, 8.0, est.PreConsumeOutputSeconds, 1e-6)
		assert.False(t, est.HasInputVideo)
	})

	t.Run("mismatched alias resolution suffix is rejected", func(t *testing.T) {
		c, _ := newJSONContext(t, "/v1/videos", `{"model":"happywan-480p","input":{"prompt":"a dog"}}`)
		c.Set("model_mapping", `{"happywan-480p":"wan3.0-video-1080p"}`)
		info := newTestRelayInfo("https://www.bgwhcm.com", "key")
		a := &TaskAdaptor{}
		a.Init(info)
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		assert.Equal(t, "invalid_model_mapping", taskErr.Code)
	})

	t.Run("ParseTaskResult extracts fractional tasks[0].seconds and ignores gen_seconds", func(t *testing.T) {
		a := &TaskAdaptor{}
		body := []byte(`{
			"id": "task_bgw_1",
			"status": "completed",
			"resolution": "720P",
			"tasks": [{
				"index": 0,
				"status": "completed",
				"seconds": 5.4,
				"gen_seconds": 42.8,
				"video_url": "https://cdn.bgwhcm.example/out.mp4",
				"download_url": "/api/portal/tasks/t1/download"
			}]
		}`)
		res, err := a.ParseTaskResult(body)
		require.NoError(t, err)
		require.NotNil(t, res.VideoUsage)
		assert.True(t, res.VideoUsage.HasOutputDuration)
		assert.InDelta(t, 5.4, res.VideoUsage.OutputVideoSeconds, 1e-6)
		assert.Equal(t, "720P", res.VideoUsage.Resolution)
		assert.Equal(t, "https://cdn.bgwhcm.example/out.mp4", res.VideoUsage.RawOutputURL)
		assert.Equal(t, "/api/portal/tasks/t1/download", res.VideoUsage.DownloadPath)

		// Channels without per-second billing can still return the measured fact
		// saved by the polling path, without inferring the reference duration.
		task := &model.Task{
			Status: model.TaskStatusSuccess,
			Data:   a.SanitizeTaskData("task_bgw_public", body),
		}
		usage := a.VideoQueryUsage(task)
		require.NotNil(t, usage)
		require.NotNil(t, usage.OutputVideoDuration)
		require.NotNil(t, usage.SR)
		assert.Equal(t, 5.4, *usage.OutputVideoDuration)
		assert.Equal(t, 720, *usage.SR)
		assert.Nil(t, usage.InputVideoDuration)
		assert.Nil(t, usage.Duration)
		assert.Nil(t, usage.FPS)
		assert.Nil(t, usage.Ratio)
	})
}

func TestReferenceVideoUsesDirectURLOrStagesOnlyInlineMedia(t *testing.T) {
	video := []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 'm', 'p', '4', '2'}
	videoURI := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	audioURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString([]byte("RIFF\x24\x00\x00\x00WAVEfmt "))
	const publicVideo = "https://media.example.com/reference.mp4?x-oss-signature=customer-signature"
	const publicLink = "https://example.com/reference"
	for _, tc := range []struct {
		name     string
		extra    string
		staging  bool
		wantPuts int
		invalid  bool
	}{
		{name: "public video and webpage stay unchanged with staging off"},
		{name: "mixed request stages inline video and audio only", staging: true, wantPuts: 2,
			extra: fmt.Sprintf(`,{"type":"reference_video","url":%q},{"type":"reference_audio","url":%q}`, videoURI, audioURI)},
		{name: "inline video needs staging", invalid: true,
			extra: fmt.Sprintf(`,{"type":"reference_video","url":%q}`, videoURI)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, driver := setupBGWHCMStorageTestEnv(t, tc.staging)
			body := fmt.Sprintf(`{"model":"wan3.0-video-720p","input":{"prompt":"p","media":[{"type":"reference_video","url":%q},{"type":"link","url":%q}%s]}}`, publicVideo, publicLink, tc.extra)
			c, _ := newJSONContext(t, "/v1/videos", body)
			info := newDisabledStagingRelayInfo()
			if tc.staging {
				info = newStagingRelayInfo("wan3.0-video-720p")
			}
			adaptor := &TaskAdaptor{}
			adaptor.Init(info)
			taskErr := adaptor.ValidateRequestAndSetAction(c, info)
			if tc.invalid {
				require.NotNil(t, taskErr)
				assert.Contains(t, taskErr.Message, "public http(s) URL")
				assert.Zero(t, driver.putCount)
				return
			}
			require.Nil(t, taskErr)
			assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
			raw, err := io.ReadAll(mustReader(t, adaptor, c, info))
			require.NoError(t, err)
			var sent JobRequest
			require.NoError(t, common.Unmarshal(raw, &sent))
			require.Len(t, sent.Media, 2+tc.wantPuts)
			assert.Equal(t, Media{Kind: "video", URL: publicVideo}, sent.Media[0])
			assert.Equal(t, Media{Kind: "link", URL: publicLink}, sent.Media[1])
			if tc.staging {
				assert.Equal(t, "video", sent.Media[2].Kind)
				assert.Equal(t, "audio", sent.Media[3].Kind)
				assert.Contains(t, sent.Media[2].URL, "https://oss-mock.example.com/")
				assert.Contains(t, sent.Media[3].URL, "https://oss-mock.example.com/")
			}
			assert.Equal(t, tc.wantPuts, driver.putCount)
			assert.NotContains(t, string(raw), "base64,")
			assert.NotContains(t, common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody), "customer-signature")
		})
	}
}

func TestReferenceVideoEstimateIncludesProbedInputSeconds(t *testing.T) {
	// Minimal ISO BMFF movie metadata with a 2.5 s duration.
	video := make([]byte, 132)
	copy(video[:20], []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	binary.BigEndian.PutUint32(video[16:20], 116)
	copy(video[20:], "moov")
	binary.BigEndian.PutUint32(video[24:28], 108)
	copy(video[28:], "mvhd")
	binary.BigEndian.PutUint32(video[44:48], 1000)
	binary.BigEndian.PutUint32(video[48:52], 2500)
	a := &TaskAdaptor{jobRequest: &JobRequest{
		Duration: 5, Resolution: "720P",
		Media: []Media{{Kind: "video", URL: "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)}},
	}}
	c, _ := newJSONContext(t, "/v1/videos", `{}`)
	snapshot := &billing_setting.VideoPricingSnapshot{
		ModelName: "wan3.0-video-720p",
		Rates:     map[string]billing_setting.VideoPerSecondRate{"720P": {InputVideoPricePerSecond: 0.1, OutputPricePerSecond: 0.2}},
	}
	estimate, taskErr := a.EstimateVideoPerSecondBilling(c, nil, snapshot)
	require.Nil(t, taskErr)
	require.NotNil(t, estimate)
	assert.True(t, estimate.HasInputVideo)
	assert.Equal(t, "probed_input_media", estimate.InputDurationSource)
	assert.Equal(t, 2.5, estimate.PreConsumeInputSeconds)
	assert.Equal(t, 5.0, estimate.PreConsumeOutputSeconds)
}

func TestHappyWanPrimeAndLegacyWan3Requests(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		modelMapping   string
		wantErrCode    string
		wantErrContain string
		wantAction     string
		wantModel      string
		wantPrompt     string
		wantRes        string
		wantRatio      string
		wantDur        int
		wantAudio      *bool
		wantMedia      []Media
	}{
		{
			name: "happywan-prime explicit 1080P 45s audio false ordered media omits seed",
			body: `{
				"model": "happywan-prime",
				"input": {
					"prompt": "多素材镜头",
					"media": [
						{"type": "reference_image", "url": "https://media.example.com/char.png"},
						{"type": "reference_audio", "url": "https://media.example.com/bgm.mp3"},
						{"type": "reference_video", "url": "https://media.example.com/motion.mp4"}
					]
				},
				"parameters": {
					"resolution": "1080P",
					"ratio": "16:9",
					"duration": 45,
					"audio": false,
					"seed": 42
				}
			}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantModel:  "happywan-prime",
			wantPrompt: "多素材镜头",
			wantRes:    "1080P",
			wantRatio:  "16:9",
			wantDur:    45,
			wantAudio:  ptr(false),
			wantMedia: []Media{
				{Kind: "image", Role: "ref", URL: "https://media.example.com/char.png"},
				{Kind: "audio", URL: "https://media.example.com/bgm.mp3"},
				{Kind: "video", URL: "https://media.example.com/motion.mp4"},
			},
		},
		{
			name: "happywan-prime explicit 720P 45s omits seed",
			body: `{
				"model": "happywan-prime",
				"input": {"prompt": "雪夜长镜头"},
				"parameters": {"resolution": "720P", "ratio": "9:16", "duration": 45, "audio": false, "seed": 0}
			}`,
			wantAction: constant.TaskActionTextGenerate,
			wantModel:  "happywan-prime",
			wantPrompt: "雪夜长镜头",
			wantRes:    "720P",
			wantRatio:  "9:16",
			wantDur:    45,
			wantAudio:  ptr(false),
		},
		{
			name: "happywan-prime explicit 480P 45s omits seed",
			body: `{
				"model": "happywan-prime",
				"input": {"prompt": "标清镜头"},
				"parameters": {"resolution": "480P", "duration": 45, "audio": false, "seed": 7}
			}`,
			wantAction: constant.TaskActionTextGenerate,
			wantModel:  "happywan-prime",
			wantPrompt: "标清镜头",
			wantRes:    "480P",
			wantRatio:  "adaptive",
			wantDur:    45,
			wantAudio:  ptr(false),
		},
		{
			name: "happywan-prime default resolution 480P 45s omits seed",
			body: `{
				"model": "happywan-prime",
				"input": {"prompt": "默认清晰度镜头"},
				"parameters": {"duration": 45, "audio": false, "seed": 99}
			}`,
			wantAction: constant.TaskActionTextGenerate,
			wantModel:  "happywan-prime",
			wantPrompt: "默认清晰度镜头",
			wantRes:    "480P",
			wantRatio:  "adaptive",
			wantDur:    45,
			wantAudio:  ptr(false),
		},
		{
			name:           "happywan-prime rejects 46s duration",
			body:           `{"model":"happywan-prime","input":{"prompt":"超时镜头"},"parameters":{"resolution":"720P","duration":46}}`,
			wantErrContain: "duration",
		},
		{
			name:           "happywan-prime rejects file document media",
			body:           `{"model":"happywan-prime","input":{"prompt":"文档镜头","media":[{"type":"file","url":"https://media.example.com/guide.pdf"}]},"parameters":{"resolution":"720P","duration":10}}`,
			wantErrCode:    "invalid_media",
			wantErrContain: "file media is not supported by BGWHCM HappyWan",
		},
		{
			name:           "happywan-prime rejects link document media",
			body:           `{"model":"happywan-prime","input":{"prompt":"网页镜头","media":[{"type":"link","url":"https://media.example.com/guide"}]},"parameters":{"resolution":"720P","duration":10}}`,
			wantErrCode:    "invalid_media",
			wantErrContain: "link media is not supported by BGWHCM HappyWan",
		},
		{
			name:         "legacy wan3 request mapped to an unqualified model still omits model",
			modelMapping: `{"wan3.0-video-720p":"legacy-wan-video"}`,
			body: `{
				"model": "wan3.0-video-720p",
				"input": {"prompt": "夕阳下的海滩"},
				"parameters": {"resolution": "720P", "ratio": "16:9", "duration": 15}
			}`,
			wantAction: constant.TaskActionTextGenerate,
			wantPrompt: "夕阳下的海滩",
			wantRes:    "720P",
			wantRatio:  "16:9",
			wantDur:    15,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newJSONContext(t, "/v1/videos", tc.body)
			if tc.modelMapping != "" {
				c.Set("model_mapping", tc.modelMapping)
			}
			info := newTestRelayInfo("https://www.bgwhcm.com", "key")
			a := &TaskAdaptor{}
			a.Init(info)

			taskErr := a.ValidateRequestAndSetAction(c, info)
			if tc.wantErrContain != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				if tc.wantErrCode != "" {
					assert.Equal(t, tc.wantErrCode, taskErr.Code)
				}
				assert.Contains(t, strings.ToLower(taskErr.Message), strings.ToLower(tc.wantErrContain))
				assert.Nil(t, a.jobRequest)
				return
			}

			require.Nil(t, taskErr)
			assert.Equal(t, tc.wantAction, info.Action)
			assert.Equal(t, map[string]float64{"seconds": float64(tc.wantDur)}, a.EstimateBilling(c, info))

			raw, err := io.ReadAll(mustReader(t, a, c, info))
			require.NoError(t, err)
			if tc.wantModel == "happywan-prime" {
				assert.Equal(t, tc.wantModel, gjson.GetBytes(raw, "model").String())
				assert.Equal(t, tc.wantPrompt, gjson.GetBytes(raw, "input.prompt").String())
				assert.Equal(t, tc.wantRes, gjson.GetBytes(raw, "parameters.resolution").String())
				assert.Equal(t, tc.wantRatio, gjson.GetBytes(raw, "parameters.ratio").String())
				assert.EqualValues(t, tc.wantDur, gjson.GetBytes(raw, "parameters.duration").Int())
				assert.Equal(t, "false", gjson.GetBytes(raw, "parameters.audio").Raw)
				assert.False(t, gjson.GetBytes(raw, "parameters.seed").Exists())
				media := gjson.GetBytes(raw, "input.media").Array()
				require.Len(t, media, len(tc.wantMedia))
				for i, item := range tc.wantMedia {
					assert.Equal(t, "reference_"+item.Kind, media[i].Get("type").String())
					assert.Equal(t, item.URL, media[i].Get("url").String())
				}
				return
			}
			assert.False(t, gjson.GetBytes(raw, "input").Exists())
			assert.False(t, gjson.GetBytes(raw, "parameters").Exists())
			assert.False(t, gjson.GetBytes(raw, "seed").Exists())

			var sent JobRequest
			require.NoError(t, common.Unmarshal(raw, &sent))
			assert.Equal(t, info.PublicTaskID, sent.ID)
			assert.Equal(t, 1, sent.Copies)
			assert.Equal(t, tc.wantPrompt, sent.Prompt)
			assert.Equal(t, tc.wantRes, sent.Resolution)
			assert.Equal(t, tc.wantRatio, sent.Ratio)
			assert.Equal(t, tc.wantDur, sent.Duration)
			assert.Equal(t, tc.wantAudio, sent.Audio)
			assert.Nil(t, sent.Seed)
			require.NotNil(t, sent.Moderation)
			assert.True(t, *sent.Moderation)
			assert.Equal(t, tc.wantMedia, sent.Media)

			if tc.wantModel != "" {
				assert.Equal(t, tc.wantModel, sent.Model)
				assert.Equal(t, tc.wantModel, gjson.GetBytes(raw, "model").String())
			} else {
				assert.Empty(t, sent.Model)
				assert.False(t, gjson.GetBytes(raw, "model").Exists())
			}
			if tc.wantAudio != nil {
				assert.True(t, gjson.GetBytes(raw, "audio").Exists())
				assert.Equal(t, *tc.wantAudio, gjson.GetBytes(raw, "audio").Bool())
			}
		})
	}
}

func TestHappyWanWatermarkSafety(t *testing.T) {
	c, _ := newJSONContext(t, "/v1/videos", `{"model":"happywan","input":{"media":[{"type":"first_frame","url":"https://media.example.com/start.jpg?Signature=private"}]},"parameters":{"watermark":true,"return_last_frame":false}}`)
	info := newTestRelayInfo("https://www.bgwhcm.com", "key")
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := io.ReadAll(mustReader(t, a, c, info))
	require.NoError(t, err)
	assert.Equal(t, "first_frame", gjson.GetBytes(body, "input.media.0.type").String())
	assert.Equal(t, "false", gjson.GetBytes(body, "parameters.return_last_frame").Raw)
	assert.NotContains(t, string(sanitizeBGWHCMRequestSnapshot(body)), "private")
	_, _, _, pending, taskErr := a.HandleSubmitResult(c, nil, context.DeadlineExceeded, info)
	require.NotNil(t, taskErr)
	assert.True(t, taskErr.SkipRetry)
	assert.False(t, pending)
	for _, frame := range []string{"http://media.example.com/last.jpg", "https://127.0.0.1/last.jpg", "https://user:pass@example.com/last.jpg", "/api/portal/tasks/abc/last_frame"} {
		body := []byte(fmt.Sprintf(`{"tasks":[{"status":"succeeded","last_frame_url":%q}]}`, frame))
		assert.False(t, gjson.GetBytes(a.SanitizeTaskData("public", body), "last_frame_url").Exists())
	}
}
