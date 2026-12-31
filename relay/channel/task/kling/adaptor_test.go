package kling

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func newJSONContext(t *testing.T, method, path, body string, modelMapping string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	if modelMapping != "" {
		c.Set("model_mapping", modelMapping)
	}
	return c, rec
}

func newRelayInfo(baseURL, apiKey, originModel, upstreamModel string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: originModel,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKling,
			ChannelBaseUrl:    baseURL,
			ApiKey:            apiKey,
			UpstreamModelName: upstreamModel,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_public_kling",
		},
	}
}

func readBuiltJSON(t *testing.T, a *TaskAdaptor, c *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	t.Helper()
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(raw, &out))
	return out
}

func TestKling4NativeValidationAndURLs(t *testing.T) {
	cases := []struct {
		name           string
		path           string
		body           string
		apiKey         string
		mapping        string
		upstreamModel  string
		wantURL        string
		wantAction     string
		wantResolution string
	}{
		{
			name:           "text-to-video defaults",
			path:           "/text-to-video/kling-4.0",
			body:           `{"prompt":"a cat"}`,
			apiKey:         "ak|sk",
			upstreamModel:  "kling-4.0",
			wantURL:        "https://api-singapore.klingai.com/text-to-video/kling-4.0",
			wantAction:     constant.TaskActionTextGenerate,
			wantResolution: "1080p",
		},
		{
			name:           "text-to-video 720p explicit 10s",
			path:           "/kling/text-to-video/kling-4.0",
			body:           `{"prompt":"a cat","settings":{"resolution":"720p","aspect_ratio":"4:3","duration":10}}`,
			apiKey:         "ak|sk",
			upstreamModel:  "kling-4.0",
			wantURL:        "https://api-singapore.klingai.com/text-to-video/kling-4.0",
			wantAction:     constant.TaskActionTextGenerate,
			wantResolution: "720p",
		},
		{
			name:           "image-to-video string duration and relay prefix",
			path:           "/image-to-video/kling-4.0",
			body:           `{"contents":[{"type":"prompt","text":"a cat"},{"type":"first_frame","url":"https://cdn.example/a.png"}],"settings":{"duration":"5"}}`,
			apiKey:         "sk-relay-key",
			upstreamModel:  "kling-4.0",
			wantURL:        "https://api-singapore.klingai.com/kling/image-to-video/kling-4.0",
			wantAction:     constant.TaskActionGenerate,
			wantResolution: "1080p",
		},
		{
			name:           "omni-video with mapped alias and feature_video",
			path:           "/omni-video/my-kling4",
			body:           `{"contents":[{"type":"prompt","text":"in the style of <<<video_1>>>"},{"type":"feature_video","url":"https://cdn.example/a.mp4","id":"video_1"}],"settings":{"resolution":"720p","aspect_ratio":"adaptive","duration":12}}`,
			apiKey:         "ak|sk",
			mapping:        `{"my-kling4":"kling-4.0"}`,
			upstreamModel:  "kling-4.0",
			wantURL:        "https://api-singapore.klingai.com/omni-video/kling-4.0",
			wantAction:     constant.TaskActionReferenceGenerate,
			wantResolution: "720p",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newJSONContext(t, http.MethodPost, tc.path, tc.body, tc.mapping)
			info := newRelayInfo("https://api-singapore.klingai.com", tc.apiKey, "", tc.upstreamModel)
			a := &TaskAdaptor{}
			a.Init(info)

			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			assert.Equal(t, tc.wantAction, info.Action)
			require.NotNil(t, a.kling4)
			assert.True(t, a.kling4.native)
			assert.Equal(t, tc.wantResolution, a.kling4.resolution)

			info.UpstreamModelName = tc.upstreamModel
			gotURL, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.wantURL, gotURL)

			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			sentBytes, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.JSONEq(t, tc.body, string(sentBytes), "native request body must pass through verbatim")
		})
	}
}

func TestKling4NativeValidationRejections(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		body    string
		wantErr string
	}{
		{"callback_url rejected", "/text-to-video/kling-4.0", `{"prompt":"a cat","options":{"callback_url":"https://client.example/hook"}}`, "options.callback_url is not supported"},
		{"external_task_id rejected", "/text-to-video/kling-4.0", `{"prompt":"a cat","options":{"external_task_id":"mine-1"}}`, "options.external_task_id is not supported"},
		{"duration above 30", "/text-to-video/kling-4.0", `{"prompt":"a cat","settings":{"duration":31}}`, "duration must be an integer from 3 to 30"},
		{"duration below 3 string", "/text-to-video/kling-4.0", `{"prompt":"a cat","settings":{"duration":"2"}}`, "duration must be an integer from 3 to 30"},
		{"fractional duration", "/text-to-video/kling-4.0", `{"prompt":"a cat","settings":{"duration":"5.5"}}`, "duration must be an integer from 3 to 30"},
		{"missing prompt on text-to-video", "/text-to-video/kling-4.0", `{"settings":{"duration":5}}`, "prompt is required"},
		{"empty contents on image-to-video", "/image-to-video/kling-4.0", `{"contents":[]}`, "contents must be a non-empty array"},
		{"empty contents on omni-video", "/omni-video/kling-4.0", `{"settings":{"duration":5}}`, "contents must be a non-empty array"},
		{"legacy model rejected on 4.0 native route", "/text-to-video/kling-v3", `{"prompt":"a cat"}`, "does not support Kling 4.0 endpoints"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newJSONContext(t, http.MethodPost, tc.path, tc.body, "")
			info := newRelayInfo("https://api.klingai.com", "ak|sk", "", "")
			a := &TaskAdaptor{}
			a.Init(info)

			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Contains(t, taskErr.Message, tc.wantErr)
		})
	}
}

func TestKling4HostProtocolSizeAspectRatioAndMetadata(t *testing.T) {
	t.Run("size mapping covers 4:3, 3:4, 21:9, 16:9, 9:16, 1:1 and omits aspect_ratio on i2v", func(t *testing.T) {
		sizeCases := []struct {
			size    string
			image   string
			wantURL string
			wantSet map[string]any
		}{
			{"720x720", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "720p", "aspect_ratio": "1:1", "duration": float64(5)}},
			{"1280x720", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "720p", "aspect_ratio": "16:9", "duration": float64(5)}},
			{"1792x1024", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "1080p", "aspect_ratio": "16:9", "duration": float64(5)}},
			{"1024x1792", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "1080p", "aspect_ratio": "9:16", "duration": float64(5)}},
			{"2560x1080", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "1080p", "aspect_ratio": "21:9", "duration": float64(5)}},
			{"1440x1080", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "1080p", "aspect_ratio": "4:3", "duration": float64(5)}},
			{"1080x1440", "", "https://api.klingai.com/text-to-video/kling-4.0", map[string]any{"resolution": "1080p", "aspect_ratio": "3:4", "duration": float64(5)}},
			{"720x1280", "https://cdn.example/a.png", "https://api.klingai.com/image-to-video/kling-4.0", map[string]any{"resolution": "720p", "duration": float64(5)}},
		}

		for _, tc := range sizeCases {
			payload := map[string]any{
				"model":   "kling-4.0",
				"prompt":  "a cat",
				"size":    tc.size,
				"seconds": 5,
			}
			if tc.image != "" {
				payload["input_reference"] = tc.image
			}
			raw, err := common.Marshal(payload)
			require.NoError(t, err)

			c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", string(raw), "")
			info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
			a := &TaskAdaptor{}
			a.Init(info)

			require.Nil(t, a.ValidateRequestAndSetAction(c, info), tc.size)
			gotURL, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.wantURL, gotURL, tc.size)

			sent := readBuiltJSON(t, a, c, info)
			assert.Equal(t, tc.wantSet, sent["settings"], tc.size)
			assert.NotContains(t, sent, "model")
			assert.NotContains(t, sent, "model_name")
			assert.NotContains(t, sent, "mode")
			assert.NotContains(t, sent, "cfg_scale")
		}
	})

	t.Run("first and last frame builds image-to-video contents without aspect_ratio", func(t *testing.T) {
		body := `{"model":"kling-4.0","prompt":"a cat","input_reference":"https://cdn.example/a.png","seconds":5,"metadata":{"image_tail":"https://cdn.example/b.png","mode":"pro"}}`
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", body, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionGenerate, info.Action)
		gotURL, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, "https://api.klingai.com/image-to-video/kling-4.0", gotURL)

		sent := readBuiltJSON(t, a, c, info)
		assert.Equal(t, map[string]any{
			"contents": []any{
				map[string]any{"type": "prompt", "text": "a cat"},
				map[string]any{"type": "first_frame", "url": "https://cdn.example/a.png"},
				map[string]any{"type": "last_frame", "url": "https://cdn.example/b.png"},
			},
			"settings": map[string]any{"duration": float64(5)},
		}, sent)
	})

	t.Run("metadata.contents with video input routes /v1/videos to omni-video", func(t *testing.T) {
		body := `{"model":"my-kling4","prompt":"style transfer","size":"1440x1080","seconds":"8","metadata":{"contents":[{"type":"feature_video","url":"https://cdn.example/ref.mp4","id":"video_1"}]}}`
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", body, `{"my-kling4":"kling-4.0"}`)
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "my-kling4", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
		gotURL, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, "https://api.klingai.com/omni-video/kling-4.0", gotURL)

		sent := readBuiltJSON(t, a, c, info)
		assert.Equal(t, map[string]any{"resolution": "1080p", "aspect_ratio": "4:3", "duration": float64(8)}, sent["settings"])
		require.Len(t, a.kling4.videoInputs, 1)
		assert.Equal(t, "feature_video", a.kling4.videoInputs[0].Type)
	})

	t.Run("multipart input_reference file upload builds image-to-video base64 first_frame", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("model", "kling-4.0"))
		require.NoError(t, w.WriteField("prompt", "animate"))
		require.NoError(t, w.WriteField("seconds", "6"))
		require.NoError(t, w.WriteField("size", "720x1280"))
		fw, err := w.CreateFormFile("input_reference", "frame.png")
		require.NoError(t, err)
		rawImg := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a}
		_, err = fw.Write(rawImg)
		require.NoError(t, err)
		require.NoError(t, w.Close())

		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", &buf)
		c.Request.Header.Set("Content-Type", w.FormDataContentType())
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		sent := readBuiltJSON(t, a, c, info)
		contents, ok := sent["contents"].([]any)
		require.True(t, ok)
		require.Len(t, contents, 2)
		assert.Equal(t, base64.StdEncoding.EncodeToString(rawImg), contents[1].(map[string]any)["url"])
		assert.Equal(t, map[string]any{"resolution": "720p", "duration": float64(6)}, sent["settings"])
	})

	t.Run("rejects invalid duration, metadata bypass, invalid size, and callback_url", func(t *testing.T) {
		badCases := []struct {
			name    string
			body    string
			wantErr string
		}{
			{"seconds 2", `{"model":"kling-4.0","prompt":"a cat","seconds":2}`, "duration must be an integer from 3 to 30"},
			{"seconds 31", `{"model":"kling-4.0","prompt":"a cat","seconds":31}`, "duration must be an integer from 3 to 30"},
			{"seconds string 45", `{"model":"kling-4.0","prompt":"a cat","seconds":"45"}`, "duration must be an integer from 3 to 30"},
			{"seconds float 5.5", `{"model":"kling-4.0","prompt":"a cat","seconds":5.5}`, "duration must be an integer from 3 to 30"},
			{"metadata.duration bypass behind valid seconds", `{"model":"kling-4.0","prompt":"a cat","seconds":5,"metadata":{"duration":31}}`, "duration must be an integer from 3 to 30"},
			{"metadata.settings.duration bypass behind valid seconds", `{"model":"kling-4.0","prompt":"a cat","seconds":5,"metadata":{"settings":{"duration":2}}}`, "duration must be an integer from 3 to 30"},
			{"invalid size", `{"model":"kling-4.0","prompt":"a cat","size":"720p"}`, "size must be WIDTHxHEIGHT"},
			{"metadata options.callback_url rejected", `{"model":"kling-4.0","prompt":"a cat","metadata":{"options":{"callback_url":"https://hook.example"}}}`, "options.callback_url is not supported"},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", tc.body, "")
				info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
				a := &TaskAdaptor{}
				a.Init(info)

				taskErr := a.ValidateRequestAndSetAction(c, info)
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Contains(t, taskErr.Message, tc.wantErr)
			})
		}
	})
}

func TestKling4EstimateVideoPerSecondBilling(t *testing.T) {
	mp4Bytes := testmedia.MP4(1000, 4250, 0, 1280, 720, false, 0) // 4.25s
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
	mockTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if r.URL.Path == "/ref.mp4" {
			http.ServeContent(rec, r, "ref.mp4", time.Unix(0, 0), bytes.NewReader(mp4Bytes))
		} else {
			rec.WriteHeader(http.StatusNotFound)
		}
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	httpClient := service.GetHttpClient()
	ssrfClient := service.GetSSRFProtectedHTTPClient()
	prevHTTPTransport, prevSSRFTransport := httpClient.Transport, ssrfClient.Transport
	httpClient.Transport = mockTransport
	ssrfClient.Transport = mockTransport
	t.Cleanup(func() {
		httpClient.Transport = prevHTTPTransport
		ssrfClient.Transport = prevSSRFTransport
	})

	snapshot := &billing_setting.VideoPricingSnapshot{
		ModelName: "kling-4.0",
		Rates: map[string]billing_setting.VideoPerSecondRate{
			"720P":  {OutputPricePerSecond: 0.14, InputVideoPricePerSecond: 0.08},
			"1080P": {OutputPricePerSecond: 0.21, InputVideoPricePerSecond: 0.12},
		},
	}

	t.Run("omitted duration reserves 30s at 1080P", func(t *testing.T) {
		c, _ := newJSONContext(t, http.MethodPost, "/text-to-video/kling-4.0", `{"prompt":"a cat"}`, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		est, taskErr := a.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.Nil(t, taskErr)
		assert.Equal(t, "1080P", est.SentResolution)
		assert.True(t, est.OutputAutoDuration)
		assert.InDelta(t, 30.0, est.PreConsumeOutputSeconds, 1e-6)
		assert.False(t, est.HasInputVideo)
	})

	t.Run("omni-video probes feature_video and reserves element conservatively", func(t *testing.T) {
		body := `{"contents":[{"type":"prompt","text":"edit"},{"type":"feature_video","url":"http://probe.test/ref.mp4"},{"type":"element","element_id":"el_1"}],"settings":{"resolution":"720p","duration":8}}`
		c, _ := newJSONContext(t, http.MethodPost, "/omni-video/kling-4.0", body, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		est, taskErr := a.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.Nil(t, taskErr)
		assert.Equal(t, "720P", est.SentResolution)
		assert.InDelta(t, 8.0, est.PreConsumeOutputSeconds, 1e-6)
		assert.True(t, est.HasInputVideo)
		assert.Equal(t, 2, est.InputVideoCount)
		assert.InDelta(t, 4.25, est.ProbedInputVideoSeconds, 1e-6)
		assert.InDelta(t, 34.25, est.PreConsumeInputSeconds, 1e-6)
		assert.Equal(t, "mixed_probe_and_element_reserve", est.InputDurationSource)
	})

	t.Run("zero input price skips video probing", func(t *testing.T) {
		zeroInSnapshot := &billing_setting.VideoPricingSnapshot{
			ModelName: "kling-4.0",
			Rates: map[string]billing_setting.VideoPerSecondRate{
				"720P": {OutputPricePerSecond: 0.14, InputVideoPricePerSecond: 0},
			},
		}
		body := `{"contents":[{"type":"prompt","text":"edit"},{"type":"base_video","url":"http://probe.test/missing.mp4"}],"settings":{"resolution":"720p","duration":5}}`
		c, _ := newJSONContext(t, http.MethodPost, "/omni-video/kling-4.0", body, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		est, taskErr := a.EstimateVideoPerSecondBilling(c, info, zeroInSnapshot)
		require.Nil(t, taskErr)
		assert.True(t, est.HasInputVideo)
		assert.Equal(t, "input_price_zero", est.InputDurationSource)
		assert.Zero(t, est.PreConsumeInputSeconds)
	})

	t.Run("legacy kling rejects video_per_second mode", func(t *testing.T) {
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", `{"model":"kling-v3","prompt":"a cat"}`, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-v3", "kling-v3")
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		_, taskErr := a.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	})
}

func TestKling4FetchParseAndNativeResponses(t *testing.T) {
	t.Run("FetchTask routes Kling 4.0 to /tasks?task_ids= and legacy to /v1/videos/...", func(t *testing.T) {
		var seenURL string
		var seenAuth string
		if service.GetHttpClient() == nil {
			service.InitHttpClient()
		}
		client := service.GetHttpClient()
		prevTransport := client.Transport
		client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenURL = r.URL.String()
			seenAuth = r.Header.Get("Authorization")
			rec := httptest.NewRecorder()
			_, _ = rec.WriteString(`{"code":0,"data":[]}`)
			return rec.Result(), nil
		})
		t.Cleanup(func() { client.Transport = prevTransport })

		a := &TaskAdaptor{}

		// Official Kling 4.0 with JWT AK|SK
		resp, err := a.FetchTask("https://api-singapore.klingai.com", "my-ak|my-secret", map[string]any{
			"task_id":        "kling_4",
			"action":         constant.TaskActionTextGenerate,
			"upstream_model": "kling-4.0",
		}, "")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, "https://api-singapore.klingai.com/tasks?task_ids=kling_4", seenURL)
		require.True(t, strings.HasPrefix(seenAuth, "Bearer "))
		tok, err := jwt.Parse(strings.TrimPrefix(seenAuth, "Bearer "), func(token *jwt.Token) (any, error) {
			return []byte("my-secret"), nil
		})
		require.NoError(t, err)
		assert.True(t, tok.Valid)
		assert.Equal(t, "my-ak", tok.Claims.(jwt.MapClaims)["iss"])

		// Relay Kling 4.0 detected via task_data envelope
		resp, err = a.FetchTask("https://gateway.example", "sk-relay", map[string]any{
			"task_id":   "task_x",
			"action":    constant.TaskActionGenerate,
			"task_data": []byte(`{"code":0,"data":{"id":"task_x","status":"submitted"}}`),
		}, "")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, "https://gateway.example/kling/tasks?task_ids=task_x", seenURL)
		assert.Equal(t, "Bearer sk-relay", seenAuth)

		// Legacy Kling keeps /v1/videos/text2video/:id
		resp, err = a.FetchTask("https://api-singapore.klingai.com", "my-ak|my-secret", map[string]any{
			"task_id":        "old_1",
			"action":         constant.TaskActionTextGenerate,
			"upstream_model": "kling-v3",
		}, "")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, "https://api-singapore.klingai.com/v1/videos/text2video/old_1", seenURL)
	})

	t.Run("ParseTaskResultForTask selects matching entry, extracts VideoUsage, and does not fabricate tokens", func(t *testing.T) {
		a := &TaskAdaptor{}
		respBody := []byte(`{
			"code": 0,
			"message": "SUCCEED",
			"data": [
				{"id": "other_task", "status": "processing"},
				{
					"id": "kling_4",
					"status": "succeeded",
					"outputs": [{"type": "video", "url": "https://cdn.example/out.mp4", "duration": "3.041"}],
					"usage": {"input_duration": "8.04"},
					"billing": [
						{"charge_type": "cash", "cash_type": "balance", "amount": "2.55", "list_price": "3", "currency": "CNY"}
					]
				}
			]
		}`)

		info, err := a.ParseTaskResultForTask("kling_4", respBody)
		require.NoError(t, err)
		assert.Equal(t, model.TaskStatusSuccess, info.Status)
		assert.Equal(t, "kling_4", info.TaskID)
		assert.Equal(t, "https://cdn.example/out.mp4", info.Url)
		assert.Zero(t, info.CompletionTokens, "Kling 4.0 cash list_price/credits must not be treated as NovaMaaS tokens")
		assert.Zero(t, info.TotalTokens)
		require.NotNil(t, info.VideoUsage)
		assert.True(t, info.VideoUsage.HasOutputDuration)
		assert.InDelta(t, 3.041, info.VideoUsage.OutputVideoSeconds, 1e-6)
		assert.True(t, info.VideoUsage.HasInputDuration)
		assert.InDelta(t, 8.04, info.VideoUsage.InputVideoSeconds, 1e-6)

		_, err = a.ParseTaskResultForTask("missing_task", respBody)
		require.ErrorContains(t, err, "no task entry")
		_, err = a.ParseTaskResultForTask("missing_task", []byte(`{"code":0,"data":{"id":"other_task","status":"succeeded"}}`))
		require.ErrorContains(t, err, "no task entry")

		// Numeric input_duration also supported
		numInputBody := []byte(`{"code":0,"data":[{"id":"kling_4","status":"succeeded","outputs":[{"type":"video","url":"https://cdn.example/out.mp4","duration":"10"}],"usage":{"input_duration":25},"billing":[{"charge_type":"unit","amount":"14.5","package_type":"video"}]}]}`)
		info, err = a.ParseTaskResultForTask("kling_4", numInputBody)
		require.NoError(t, err)
		require.NotNil(t, info.VideoUsage)
		assert.InDelta(t, 25.0, info.VideoUsage.InputVideoSeconds, 1e-6)
		assert.Zero(t, info.TotalTokens)

		// Statuses
		for _, tc := range []struct {
			raw     string
			want    model.TaskStatus
			wantErr bool
		}{
			{"submitted", model.TaskStatusSubmitted, false},
			{"processing", model.TaskStatusInProgress, false},
			{"failed", model.TaskStatusFailure, false},
			{"paused", "", true},
		} {
			body := []byte(`{"code":0,"data":[{"id":"kling_4","status":"` + tc.raw + `","message":"content check failed"}]}`)
			parsed, err := a.ParseTaskResultForTask("kling_4", body)
			if tc.wantErr {
				require.Error(t, err, tc.raw)
				continue
			}
			require.NoError(t, err, tc.raw)
			assert.Equal(t, string(tc.want), parsed.Status, tc.raw)
			if tc.raw == "failed" {
				assert.Equal(t, "content check failed", parsed.Reason)
			}
		}
	})

	t.Run("ConvertToOpenAIVideo and BuildKling4NativeTaskResponse hide upstream id and reflect gateway failure", func(t *testing.T) {
		a := &TaskAdaptor{}
		task := &model.Task{
			TaskID:    "task_public",
			Status:    model.TaskStatusSuccess,
			Progress:  "100%",
			CreatedAt: 1700000000,
			UpdatedAt: 1700000060,
			Properties: model.Properties{
				OriginModelName:   "kling-4.0",
				UpstreamModelName: "kling-4.0",
			},
			PrivateData: model.TaskPrivateData{UpstreamTaskID: "kling_4_secret"},
			Data: json.RawMessage(`{
				"code": 0,
				"message": "SUCCEED",
				"request_id": "req-2",
				"data": [{
					"id": "kling_4_secret",
					"status": "succeeded",
					"create_time": 1700000000000,
					"update_time": 1700000060000,
					"outputs": [{"type": "video", "url": "https://cdn.example/out.mp4", "duration": "10"}]
				}]
			}`),
		}

		openAIBytes, err := a.ConvertToOpenAIVideo(task)
		require.NoError(t, err)
		var ov map[string]any
		require.NoError(t, common.Unmarshal(openAIBytes, &ov))
		assert.Equal(t, "task_public", ov["id"])
		assert.Equal(t, "kling-4.0", ov["model"])
		assert.Equal(t, "completed", ov["status"])
		assert.Equal(t, "10", ov["seconds"])
		assert.Equal(t, "https://cdn.example/out.mp4", ov["metadata"].(map[string]any)["url"])

		// Gateway failed a task whose last upstream reply still read processing
		timedOut := &model.Task{
			TaskID:      "task_public",
			Status:      model.TaskStatusFailure,
			FailReason:  "task timed out",
			CreatedAt:   1700000000,
			UpdatedAt:   1700000060,
			PrivateData: model.TaskPrivateData{UpstreamTaskID: "kling_4_secret"},
			Data:        json.RawMessage(`{"code":0,"message":"SUCCEED","request_id":"req-3","data":[{"id":"kling_4_secret","status":"processing","create_time":1700000000000}]}`),
		}
		nativeBytes, err := BuildKling4NativeTaskResponse([]*model.Task{timedOut}, "fallback-req")
		require.NoError(t, err)
		assert.NotContains(t, string(nativeBytes), "kling_4_secret")
		var nativeResp map[string]any
		require.NoError(t, common.Unmarshal(nativeBytes, &nativeResp))
		assert.Equal(t, "req-3", nativeResp["request_id"])
		entry := nativeResp["data"].([]any)[0].(map[string]any)
		assert.Equal(t, "task_public", entry["id"])
		assert.Equal(t, "failed", entry["status"])
		assert.Equal(t, "task timed out", entry["message"])
		assert.Equal(t, float64(1700000060000), entry["update_time"])
	})
}

func TestLegacyKlingPreservedAndBounded(t *testing.T) {
	t.Run("legacy model keeps requestPayload, final_unit_deduction, and ConvertToOpenAIVideo", func(t *testing.T) {
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", `{"model":"my-v26","prompt":"a cat","size":"1280x720","duration":5,"metadata":{"mode":"pro"}}`, `{"my-v26":"kling-v2-6"}`)
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "my-v26", "kling-v2-6")
		a := &TaskAdaptor{}
		a.Init(info)

		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		assert.Nil(t, a.kling4)
		assert.Nil(t, a.EstimateBilling(c, info))

		sent := readBuiltJSON(t, a, c, info)
		assert.Equal(t, "kling-v2-6", sent["model_name"])
		assert.Equal(t, "kling-v2-6", sent["model"])
		assert.Equal(t, "pro", sent["mode"])
		assert.Equal(t, "5", sent["duration"])
		assert.Equal(t, "16:9", sent["aspect_ratio"])

		// Legacy response parsing keeps final_unit_deduction -> CompletionTokens/TotalTokens
		legacyResp := []byte(`{"code":0,"message":"SUCCEED","data":{"task_id":"legacy_1","task_status":"succeed","created_at":1700000000,"updated_at":1700000050,"final_unit_deduction":"4.5","task_result":{"videos":[{"url":"https://cdn.example/old.mp4","duration":"5"}]}}}`)
		parsed, err := a.ParseTaskResult(legacyResp)
		require.NoError(t, err)
		assert.Equal(t, model.TaskStatusSuccess, parsed.Status)
		assert.Equal(t, "legacy_1", parsed.TaskID)
		assert.Equal(t, "https://cdn.example/old.mp4", parsed.Url)
		assert.Equal(t, 5, parsed.CompletionTokens)
		assert.Equal(t, 5, parsed.TotalTokens)

		// ConvertToOpenAIVideo preserves legacy shape
		ovBytes, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID: "task_old_pub", Status: model.TaskStatusSuccess, Progress: "100%", Data: legacyResp,
		})
		require.NoError(t, err)
		var ov map[string]any
		require.NoError(t, common.Unmarshal(ovBytes, &ov))
		assert.Equal(t, "task_old_pub", ov["id"])
		assert.Equal(t, "5", ov["seconds"])
		assert.Equal(t, "https://cdn.example/old.mp4", ov["metadata"].(map[string]any)["url"])
	})

	t.Run("legacy metadata.duration cannot bypass MaxTaskDurationSeconds", func(t *testing.T) {
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", `{"model":"kling-v3","prompt":"a cat","duration":5,"metadata":{"duration":3601}}`, "")
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-v3", "kling-v3")
		a := &TaskAdaptor{}
		a.Init(info)

		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Contains(t, taskErr.Message, "duration must be a positive integer of at most 3600")
	})

	t.Run("legacy /kling/v1 route rejects kling-4.0", func(t *testing.T) {
		c, _ := newJSONContext(t, http.MethodPost, "/v1/video/generations", `{"model":"kling-4.0","prompt":"a cat"}`, "")
		c.Set(constant.ContextKeyKlingLegacyV1Route, true)
		info := newRelayInfo("https://api.klingai.com", "ak|sk", "kling-4.0", "kling-4.0")
		a := &TaskAdaptor{}
		a.Init(info)

		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Contains(t, taskErr.Message, "not supported on legacy /kling/v1/videos")
	})
}

func TestKlingHostPreservesOfficialParameters(t *testing.T) {
	for _, tc := range []struct{ model, endpoint, fields string }{
		{"kling-4.0-flash", "text-to-video", `"prompt":"  sunset  ","settings":{"duration":20,"resolution":"720p","aspect_ratio":"16:9"},"options":{"watermark_info":{"enabled":false}}`},
		{"kling-4.0", "image-to-video", `"contents":[{"type":"prompt","text":"move"},{"type":"middle_frame","id":"scene_1","url":"https://example.org/a.png"}],"settings":{"duration":6,"resolution":"1080p"}`},
		{"kling-4.0", "omni-video", `"contents":[{"type":"prompt","text":"use @voice_1"},{"type":"voice","voice_id":"v1","id":"voice_1"}],"settings":{"audio":"native","dynamic_range":"hdr","resolution":"1080p"}`},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			info := newRelayInfo("https://relay.example", "sk-test", tc.model, tc.model)
			a := TaskAdaptor{}
			a.Init(info)
			c, _ := newJSONContext(t, http.MethodPost, "/v1/video/generations", `{"model":"`+tc.model+`",`+tc.fields+"}", "")
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			target, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, "https://relay.example/kling/"+tc.endpoint+"/"+tc.model, target)
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.JSONEq(t, "{"+tc.fields+"}", string(raw))
		})
	}
}

func TestKlingHostRejectsConflictingOrUnsupportedFields(t *testing.T) {
	for _, fields := range []string{
		`"settings":{"duration":31}`,
		`"settings":{"duration":3},"seconds":5`,
		`"settings":{"resolution":"4k"},"metadata":{"settings":{"resolution":"720p"}}`,
		`"settings":{"resolution":"720p","dynamic_range":"hdr"}`,
		`"options":{"callback_url":"https://example.org/callback"}`,
		`"contents":[{"type":"first_frame","url":"u"}],"image":"other"`,
		`"contents":[{"type":"prompt","text":"different"}]`,
		`"contents":[{"type":"voice","voice_id":"v1"},{"type":"base_video","url":"u"}],"settings":{"audio":"original"}`,
	} {
		c, _ := newJSONContext(t, http.MethodPost, "/v1/videos", `{"model":"kling-4.0","prompt":"test",`+fields+"}", "")
		info := newRelayInfo("https://relay.example", "sk-test", "kling-4.0", "kling-4.0")
		a := TaskAdaptor{}
		a.Init(info)
		e := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, e, fields)
		assert.Equal(t, http.StatusBadRequest, e.StatusCode, fields)
	}
}
