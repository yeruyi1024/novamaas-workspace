package ali

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/abema/go-mp4"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func testRelayInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
}

func TestConvertToAliRequestWan27I2VBuildsMediaFromImage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:    "wan2.7-i2v",
		Prompt:   "animate the first frame",
		Image:    "https://example.com/first.png",
		Size:     "720p",
		Duration: 10,
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "wan2.7-i2v", aliReq.Model)
	require.Equal(t, "720P", aliReq.Parameters.Resolution)
	assert.Equal(t, 10, aliReq.Parameters.Duration)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
	}, aliReq.Input.Media)
	require.Empty(t, aliReq.Input.ImgURL)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"media"`)
	require.NotContains(t, string(body), `"img_url"`)
}

func TestConvertToAliRequestWan27I2VBuildsFirstAndLastFrameFromImages(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "interpolate between frames",
		Images: []string{
			"https://example.com/first.png",
			"https://example.com/last.png",
		},
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VPrefersImageBeforeImagesAndInputReference(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:          "wan2.7-i2v",
		Prompt:         "use the direct image",
		Image:          " https://example.com/direct.png ",
		Images:         []string{"https://example.com/images-first.png", " https://example.com/images-last.png "},
		InputReference: "https://example.com/input-reference.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/direct.png"},
		{Type: "last_frame", URL: "https://example.com/images-last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VFallsBackToFirstNonEmptyImage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "skip blank images",
		Image:  " ",
		Images: []string{
			" ",
			" https://example.com/first.png ",
			" https://example.com/last.png ",
		},
		InputReference: "https://example.com/input-reference.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VKeepsExplicitMetadataMedia(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:          "wan2.7-i2v",
		Prompt:         "continue the clip",
		Image:          "https://example.com/direct.png",
		Images:         []string{"https://example.com/images-first.png", "https://example.com/images-last.png"},
		InputReference: "https://example.com/input-reference.png",
		Metadata: map[string]interface{}{
			"input": map[string]interface{}{
				"media": []interface{}{
					map[string]interface{}{
						"type": "first_clip",
						"url":  "https://example.com/input.mp4",
					},
				},
			},
		},
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_clip", URL: "https://example.com/input.mp4"},
	}, aliReq.Input.Media)
	require.Empty(t, aliReq.Input.ImgURL)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"media"`)
	require.NotContains(t, string(body), `"img_url"`)
}

func TestConvertToAliRequestWan27I2VRequiresMedia(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "animate without a frame",
	}

	_, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "requires image"))
}

func TestConvertToAliRequestWan25I2VKeepsLegacyImgURL(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.5-i2v-preview",
		Prompt: "animate the first frame",
		Image:  "https://example.com/first.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "https://example.com/first.png", aliReq.Input.ImgURL)
	require.Empty(t, aliReq.Input.Media)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"img_url"`)
	require.NotContains(t, string(body), `"media"`)
}

func TestBuildRequestBodyRecordsAliUpstreamSnapshot(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:  "wan2.5-i2v-preview",
		Prompt: "animate the first frame",
		Image:  "https://example.com/first.png",
	})
	info := testRelayInfo()
	info.OriginModelName = "wan2.5-i2v-preview"

	body, err := (&TaskAdaptor{}).BuildRequestBody(c, info)
	require.NoError(t, err)
	upstreamBody, err := io.ReadAll(body)
	require.NoError(t, err)

	assert.JSONEq(t, string(upstreamBody), common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody))
}

func TestTaskAdaptorParseTaskResultAcceptsWan3FractionalUsage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	responseBody := []byte(`{
		"request_id": "request-id",
		"output": {
			"task_id": "upstream-task-id",
			"task_status": "SUCCEEDED",
			"video_url": "https://example.com/video.mp4"
		},
		"usage": {
			"video_count": 1,
			"duration": 5.0,
			"SR": 720,
			"output_video_duration": 5.0,
			"input_video_duration": 0.0,
			"fps": 30,
			"ratio": "16:9"
		}
	}`)

	result, err := adaptor.ParseTaskResult(responseBody)

	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://example.com/video.mp4", result.Url)
}

func TestWan3RequestCompatibility(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		parameters    string
		input         string
		media         bool
		seconds       float64
		upstreamModel string
	}{
		{
			name:       "mapped wan3 model keeps flat parameters",
			body:       `{"model":"public-video","prompt":"animate","image":"https://example.com/image.png","audio":"false","resolution":"720P","ratio":"16:9"}`,
			parameters: `{"audio":false,"resolution":"720P","ratio":"16:9","duration":5,"prompt_extend":true}`,
			media:      true, seconds: 5, upstreamModel: "wan3.0-video",
		},
		{
			name:       "flat string audio and legacy image",
			body:       `{"model":"wan3.0-video","prompt":"animate","image":"https://example.com/image.png","audio":"false","ratio":"16:9","resolution":"720P","duration":10}`,
			parameters: `{"audio":false,"ratio":"16:9","resolution":"720P","duration":10,"prompt_extend":true}`,
			media:      true, seconds: 10,
		},
		{
			name:       "metadata size tier and boolean string",
			body:       `{"model":"wan3.0-video","prompt":"animate","metadata":{"parameters":{"size":"1080p","audio":"false"}}}`,
			parameters: `{"audio":false,"resolution":"1080P","duration":5,"prompt_extend":true}`,
			seconds:    5,
		},
		{
			name:       "existing nested metadata preserves false and zero",
			body:       `{"model":"wan3.0-video","prompt":"animate","metadata":{"parameters":{"audio":false,"ratio":"9:16","resolution":"480P","prompt_extend":false,"watermark":false,"seed":0,"duration":8}}}`,
			parameters: `{"audio":false,"ratio":"9:16","resolution":"480P","duration":8,"prompt_extend":false,"watermark":false,"seed":0}`,
			seconds:    8,
		},
		{
			name:       "official input and parameters",
			body:       `{"model":"wan3.0-video-prime","input":{"prompt":"animate","media":[{"type":"reference_image","url":"https://example.com/image.png"}]},"parameters":{"audio":"false","ratio":"adaptive","resolution":"720P","duration":12}}`,
			parameters: `{"audio":false,"ratio":"adaptive","resolution":"720P","duration":12,"prompt_extend":true}`,
			input:      `{"prompt":"animate","media":[{"type":"reference_image","url":"https://example.com/image.png"}]}`,
			media:      true, seconds: 12,
		},
		{
			name:       "official references preserve order and override legacy images",
			body:       `{"model":"wan3.0-video","image":"https://example.com/unused.png","images":["https://example.com/unused-first.png","https://example.com/unused-last.png"],"input":{"prompt":"reference image 2 and video 1 with audio 1","media":[{"type":"reference_image","url":"https://example.com/one.png"},{"type":"reference_video","url":"https://example.com/video.mp4"},{"type":"reference_image","url":"https://example.com/two.png"},{"type":"reference_audio","url":"https://example.com/audio.mp3"}]}}`,
			parameters: `{"resolution":"720P","duration":5,"prompt_extend":true}`,
			input:      `{"prompt":"reference image 2 and video 1 with audio 1","media":[{"type":"reference_image","url":"https://example.com/one.png"},{"type":"reference_video","url":"https://example.com/video.mp4"},{"type":"reference_image","url":"https://example.com/two.png"},{"type":"reference_audio","url":"https://example.com/audio.mp3"}]}`,
			media:      true, seconds: 5,
		},
		{
			name:       "official first and last frames preserve media URLs",
			body:       `{"model":"wan3.0-video","input":{"prompt":"transition","media":[{"type":"first_frame","url":"data:image/png;base64,aGVsbG8="},{"type":"last_frame","url":"oss://dashscope-instant/last.png"}]}}`,
			parameters: `{"resolution":"720P","duration":5,"prompt_extend":true}`,
			input:      `{"prompt":"transition","media":[{"type":"first_frame","url":"data:image/png;base64,aGVsbG8="},{"type":"last_frame","url":"oss://dashscope-instant/last.png"}]}`,
			media:      true, seconds: 5,
		},
		{
			name:       "official file input without parameters",
			body:       `{"model":"wan3.0-video","input":{"media":[{"type":"file","url":"https://example.com/document.pdf"}]}}`,
			parameters: `{"resolution":"720P","duration":5,"prompt_extend":true}`,
			input:      `{"media":[{"type":"file","url":"https://example.com/document.pdf"}]}`,
			media:      true, seconds: 5,
		},
		{
			name:       "metadata link input overrides official media",
			body:       `{"model":"wan3.0-video","prompt":"summarize","input":{"media":[{"type":"first_frame","url":"https://example.com/unused.png"}]},"metadata":{"input":{"media":[{"type":"link","url":"https://example.com/article"},{"type":"reference_audio","url":"https://example.com/audio.mp3"}]}}}`,
			parameters: `{"resolution":"720P","duration":5,"prompt_extend":true}`,
			input:      `{"prompt":"summarize","media":[{"type":"link","url":"https://example.com/article"},{"type":"reference_audio","url":"https://example.com/audio.mp3"}]}`,
			media:      true, seconds: 5,
		},
		{
			name:       "metadata wins per field without dropping flat ratio",
			body:       `{"model":"wan3.0-video","prompt":"animate","audio":true,"ratio":"16:9","parameters":{"audio":true,"resolution":"720P","duration":10},"metadata":{"parameters":{"audio":"false","duration":6}}}`,
			parameters: `{"audio":false,"ratio":"16:9","resolution":"720P","duration":6,"prompt_extend":true}`,
			seconds:    6,
		},
		{
			name:       "legacy pixel size maps to official fields",
			body:       `{"model":"wan3.0-video","prompt":"animate","size":"1280*720"}`,
			parameters: `{"ratio":"16:9","resolution":"720P","duration":5,"prompt_extend":true}`,
			seconds:    5,
		},
		{
			name:       "explicit resolution overrides legacy pixel size",
			body:       `{"model":"wan3.0-video","prompt":"animate","size":"1280x720","parameters":{"resolution":"1080P","ratio":"9:16"}}`,
			parameters: `{"ratio":"9:16","resolution":"1080P","duration":5,"prompt_extend":true}`,
			seconds:    5,
		},
		{
			name:       "official media without prompt",
			body:       `{"model":"wan3.0-video","input":{"media":[{"type":"first_frame","url":"https://example.com/image.png"}]}}`,
			parameters: `{"resolution":"720P","duration":5,"prompt_extend":true}`,
			media:      true, seconds: 5,
		},
		{
			name:          "tiered 720p 15s 9:16 customer sample mapped to wan3.0-video",
			body:          `{"model":"wan3.0-video-720p","input":{"prompt":"竖屏实拍，镜头固定。\n0–15秒，窗帘随微风摆动。"},"parameters":{"resolution":"720P","duration":15,"ratio":"9:16"}}`,
			parameters:    `{"resolution":"720P","duration":15,"ratio":"9:16","prompt_extend":true}`,
			input:         `{"prompt":"竖屏实拍，镜头固定。\n0–15秒，窗帘随微风摆动。"}`,
			seconds:       15,
			upstreamModel: "wan3.0-video",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(tt.body))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			info := testRelayInfo()
			adaptor := &TaskAdaptor{}
			if tt.upstreamModel != "" {
				c.Set("model_mapping", `{"public-video":"wan3.0-video","wan3.0-video-720p":"wan3.0-video"}`)
			}
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
			if tt.upstreamModel != "" {
				info.IsModelMapped = true
				info.UpstreamModelName = tt.upstreamModel
			}
			body, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(body)
			require.NoError(t, err)
			var upstream struct {
				Model      string         `json:"model"`
				Input      AliVideoInput  `json:"input"`
				Parameters map[string]any `json:"parameters"`
			}
			require.NoError(t, common.Unmarshal(data, &upstream))
			if tt.upstreamModel != "" {
				assert.Equal(t, tt.upstreamModel, upstream.Model)
			}
			parameters, err := common.Marshal(upstream.Parameters)
			require.NoError(t, err)
			assert.JSONEq(t, tt.parameters, string(parameters))
			if tt.input != "" {
				input, err := common.Marshal(upstream.Input)
				require.NoError(t, err)
				assert.JSONEq(t, tt.input, string(input))
			}
			assert.Equal(t, tt.media, len(upstream.Input.Media) > 0)
			assert.Empty(t, upstream.Input.ImgURL)
			assert.Equal(t, tt.seconds, adaptor.EstimateBilling(c, info)["seconds"])
		})
	}
}

func TestWan3RejectsInvalidParametersBeforeBilling(t *testing.T) {
	for _, parameters := range []string{
		`{"audio":"invalid"}`, `{"ratio":"2:1"}`, `{"resolution":"4K"}`,
		`{"duration":-1}`, `{"duration":0}`, `{"duration":31}`, `{"duration":3601}`,
		`null`,
	} {
		t.Run(parameters, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"wan3.0-video","prompt":"animate","metadata":{"parameters":`+parameters+`}}`))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			err := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, testRelayInfo())
			require.NotNil(t, err)
			assert.Equal(t, http.StatusBadRequest, err.StatusCode)
			_, stored := c.Get("task_request")
			assert.False(t, stored)
		})
	}
}

func TestWan3ChannelParameterOverrides(t *testing.T) {
	for _, tt := range []struct {
		name, body, condition, path string
		upstreamModel               string
		value                       any
		resolution                  string
		duration                    float64
		invalid                     bool
	}{
		{name: "official media with configured size", body: `{"model":"wan3.0-video-480p","input":{"prompt":"animate","media":[{"type":"reference_image","url":"https://example.com/a.png"},{"type":"reference_audio","url":"https://example.com/a.mp3"}]},"parameters":{"audio":false}}`, condition: "wan3.0-video-480p", path: "size", value: "480p", resolution: "480P", duration: 5},
		{name: "flat request", body: `{"model":"wan3.0-video-480p","prompt":"animate","audio":"false"}`, condition: "wan3.0-video-480p", path: "size", value: "480p", resolution: "480P", duration: 5},
		{name: "legacy metadata request", body: `{"model":"wan3.0-video-480p","prompt":"animate","metadata":{"parameters":{"audio":false}}}`, condition: "wan3.0-video-480p", path: "size", value: "480p", resolution: "480P", duration: 5},
		{name: "screenshot typo does not match", body: `{"model":"wan3.0-video-480p","prompt":"animate"}`, condition: "wan3-video-480p", path: "size", value: "480p", resolution: "720P", duration: 5},
		{name: "configured arbitrary public alias", body: `{"model":"customer-video","prompt":"animate"}`, condition: "customer-video", path: "size", value: "1080p", resolution: "1080P", duration: 5},
		{name: "explicit resolution still takes priority over size", body: `{"model":"wan3.0-video-480p","prompt":"animate","parameters":{"resolution":"1080P"}}`, condition: "wan3.0-video-480p", path: "size", value: "480p", resolution: "1080P", duration: 5},
		{name: "nested resolution override", body: `{"model":"wan3.0-video-480p","prompt":"animate","parameters":{"resolution":"1080P"}}`, condition: "wan3.0-video-480p", path: "parameters.resolution", value: "480P", resolution: "480P", duration: 5},
		{name: "duration used by billing and upstream", body: `{"model":"wan3.0-video-480p","prompt":"animate"}`, condition: "wan3.0-video-480p", path: "parameters.duration", value: 8, resolution: "720P", duration: 8},
		{name: "invalid override rejected before billing", body: `{"model":"wan3.0-video-480p","prompt":"animate"}`, condition: "wan3.0-video-480p", path: "parameters.duration", value: 1000000, invalid: true},
		{name: "legacy Ali model stays outside new override path", body: `{"model":"wan2.5-i2v-preview","prompt":"animate"}`, condition: "wan2.5-i2v-preview", path: "size", value: "480p", resolution: "1080P", duration: 5, upstreamModel: "wan2.5-i2v-preview"},
		{name: "model changes require model mapping", body: `{"model":"wan3.0-video-480p","prompt":"animate"}`, condition: "wan3.0-video-480p", path: "model", value: "different-model", invalid: true},
		{name: "invalid size rejected", body: `{"model":"wan3.0-video-480p","prompt":"animate"}`, condition: "wan3.0-video-480p", path: "size", value: "invalid", invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(tt.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("model_mapping", `{"wan3.0-video-480p":"wan3.0-video","customer-video":"wan3.0-video"}`)
			info := testRelayInfo()
			var original relaycommon.TaskSubmitReq
			require.NoError(t, common.Unmarshal([]byte(tt.body), &original))
			info.OriginModelName = original.Model
			info.UpstreamModelName = original.Model
			info.ParamOverride = map[string]any{"operations": []any{map[string]any{
				"path": tt.path, "mode": "set", "value": tt.value, "logic": "AND",
				"conditions": []any{map[string]any{"path": "original_model", "mode": "full", "value": tt.condition}},
			}}}
			adaptor := &TaskAdaptor{}
			taskErr := adaptor.ValidateRequestAndSetAction(c, info)
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			raw, err := storage.Bytes()
			require.NoError(t, err)
			assert.Equal(t, tt.body, string(raw))
			if tt.invalid {
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Nil(t, adaptor.wan3Request)
				return
			}
			require.Nil(t, taskErr)
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			assert.Equal(t, original.Model, info.OriginModelName, "channel overrides must preserve the pricing model")
			assert.Equal(t, tt.duration, adaptor.EstimateBilling(c, info)["seconds"])
			reader, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			var request wan3VideoRequest
			require.NoError(t, common.Unmarshal(body, &request))
			expectedModel := tt.upstreamModel
			if expectedModel == "" {
				expectedModel = "wan3.0-video"
			}
			assert.Equal(t, expectedModel, request.Model)
			assert.Equal(t, tt.resolution, request.Parameters.Resolution)
			assert.Equal(t, int(tt.duration), *request.Parameters.Duration)
			if strings.Contains(tt.body, `"audio"`) {
				require.NotNil(t, request.Parameters.Audio)
				assert.False(t, bool(*request.Parameters.Audio))
			}
			if original.Model == "wan3.0-video-480p" && strings.Contains(tt.body, `"media"`) {
				assert.Equal(t, []AliVideoMedia{{Type: "reference_image", URL: "https://example.com/a.png"}, {Type: "reference_audio", URL: "https://example.com/a.mp3"}}, request.Input.Media)
			}
		})
	}
}

func TestAliWan3UnaffectedByBGWHCMTopLevelFrameAliases(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := `{"model":"wan3.0-video","prompt":"a cat","first_frame_image":123,"messages":[{"role":"user","content":"ignored"}]}`
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })

	info := testRelayInfo()
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	assert.Equal(t, constant.TaskActionTextGenerate, info.Action)

	reader, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	var sent wan3VideoRequest
	require.NoError(t, common.Unmarshal(raw, &sent))
	assert.Equal(t, "a cat", sent.Input.Prompt)
	assert.Empty(t, sent.Input.Media)
}

type aliTestWriteSeeker struct {
	buf []byte
	pos int64
}

func (m *aliTestWriteSeeker) Write(p []byte) (int, error) {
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

func (m *aliTestWriteSeeker) Seek(offset int64, whence int) (int64, error) {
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

func buildAliTestMP4DataURI(t *testing.T, timescale, duration uint32, width, height uint16) string {
	t.Helper()
	var buf aliTestWriteSeeker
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
	writeBox(mp4.BoxTypeFtyp(), &mp4.Ftyp{
		MajorBrand:   [4]byte{'i', 's', 'o', 'm'},
		MinorVersion: 512,
	})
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
	return "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(buf.buf)
}

func TestAliHappyWanAndVideoPerSecondBillingEstimate(t *testing.T) {
	bs := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	prevModes := bs.BillingMode
	prevVideo := bs.VideoPricing
	t.Cleanup(func() {
		bs.BillingMode = prevModes
		bs.VideoPricing = prevVideo
	})
	bs.BillingMode = map[string]string{
		"happywan":          billing_setting.BillingModeVideoPerSecond,
		"wan3.0-video-480p": billing_setting.BillingModeVideoPerSecond,
	}
	bs.VideoPricing = map[string]billing_setting.VideoPricingConfig{
		"happywan": {
			Resolutions: map[string]billing_setting.VideoPerSecondRate{
				"480P":  {OutputPricePerSecond: 0.05, InputVideoPricePerSecond: 0.02},
				"720P":  {OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04},
				"1080P": {OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08},
			},
		},
		"wan3.0-video-480p": {
			OutputPricePerSecond:     lo.ToPtr(0.05),
			InputVideoPricePerSecond: lo.ToPtr(0.02),
		},
	}

	t.Run("happywan probes fractional input reference video and allows auto duration -1", func(t *testing.T) {
		videoURI := buildAliTestMP4DataURI(t, 1000, 4350, 1280, 720)
		body := `{"model":"happywan","input":{"prompt":"continue motion","media":[{"type":"reference_video","url":"` + videoURI + `"}]},"parameters":{"duration":-1,"resolution":"1080p"}}`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := testRelayInfo()
		adaptor := &TaskAdaptor{}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

		snapshot, ok := billing_setting.ResolveVideoPricingSnapshot("happywan")
		require.True(t, ok)
		est, taskErr := adaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.Nil(t, taskErr)
		assert.Equal(t, "1080P", est.SentResolution)
		assert.True(t, est.OutputAutoDuration)
		assert.InDelta(t, 30.0, est.PreConsumeOutputSeconds, 1e-6)
		assert.True(t, est.HasInputVideo)
		assert.Equal(t, 1, est.InputVideoCount)
		assert.InDelta(t, 4.35, est.ProbedInputVideoSeconds, 1e-6)
		assert.InDelta(t, 4.35, est.PreConsumeInputSeconds, 1e-6)
		assert.Equal(t, "probed_input_media", est.InputDurationSource)

		// The estimate sees the raw data URI before the storage-backed outbound
		// step, which is covered by the controller integration test.
		raw, err := common.Marshal(adaptor.wan3Request)
		require.NoError(t, err)
		var sent wan3VideoRequest
		require.NoError(t, common.Unmarshal(raw, &sent))
		assert.Equal(t, "happywan", sent.Model)
		assert.Equal(t, "1080P", sent.Parameters.Resolution)
		require.NotNil(t, sent.Parameters.Duration)
		assert.Equal(t, -1, *sent.Parameters.Duration)
	})

	t.Run("oss:// input video uses conservative reserve instead of zero", func(t *testing.T) {
		body := `{"model":"happywan","input":{"prompt":"ref","media":[{"type":"reference_video","url":"oss://dashscope-instant/clip.mp4"}]},"parameters":{"duration":5,"resolution":"720P"}}`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := testRelayInfo()
		adaptor := &TaskAdaptor{}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

		snapshot, ok := billing_setting.ResolveVideoPricingSnapshot("happywan")
		require.True(t, ok)
		est, taskErr := adaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.Nil(t, taskErr)
		assert.True(t, est.HasInputVideo)
		assert.Equal(t, 0.0, est.ProbedInputVideoSeconds)
		assert.InDelta(t, 30.0, est.PreConsumeInputSeconds, 1e-6)
		assert.Equal(t, "oss_conservative_reserve", est.InputDurationSource)
	})

	t.Run("unprobable input reference video is rejected instead of billed free", func(t *testing.T) {
		body := `{"model":"happywan","input":{"prompt":"ref","media":[{"type":"reference_video","url":"data:video/mp4;base64,bm90LWEtdmlkZW8="}]},"parameters":{"duration":5,"resolution":"720P"}}`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := testRelayInfo()
		adaptor := &TaskAdaptor{}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

		snapshot, ok := billing_setting.ResolveVideoPricingSnapshot("happywan")
		require.True(t, ok)
		_, taskErr := adaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Equal(t, "invalid_input_video", taskErr.Code)
	})

	t.Run("resolution alias omitting resolution sends 720P and rejects when only 480P is priced", func(t *testing.T) {
		body := `{"model":"wan3.0-video-480p","input":{"prompt":"omitted resolution"}}`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("model_mapping", `{"wan3.0-video-480p":"wan3.0-video"}`)
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := testRelayInfo()
		adaptor := &TaskAdaptor{}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

		snapshot, ok := billing_setting.ResolveVideoPricingSnapshot("wan3.0-video-480p")
		require.True(t, ok)
		_, taskErr := adaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
		require.NotNil(t, taskErr)
		assert.Equal(t, "video_pricing_resolution_not_configured", taskErr.Code)
	})

	t.Run("ParseTaskResult extracts fractional output and input video durations plus SR", func(t *testing.T) {
		adaptor := &TaskAdaptor{}
		resp := []byte(`{
			"request_id": "req-1",
			"output": {
				"task_id": "ali-1",
				"task_status": "SUCCEEDED",
				"video_url": "https://cdn.example.com/out.mp4"
			},
			"usage": {
				"video_count": 1,
				"duration": 6.45,
				"SR": 1080,
				"output_video_duration": 6.45,
				"input_video_duration": 4.35
			}
		}`)
		res, err := adaptor.ParseTaskResult(resp)
		require.NoError(t, err)
		require.NotNil(t, res.VideoUsage)
		assert.True(t, res.VideoUsage.HasOutputDuration)
		assert.InDelta(t, 6.45, res.VideoUsage.OutputVideoSeconds, 1e-6)
		assert.True(t, res.VideoUsage.HasInputDuration)
		assert.InDelta(t, 4.35, res.VideoUsage.InputVideoSeconds, 1e-6)
		assert.Equal(t, "1080P", res.VideoUsage.Resolution)
		assert.Equal(t, "https://cdn.example.com/out.mp4", res.VideoUsage.RawOutputURL)
	})
}

func TestHappyWanCanonicalMediaRequestPreservesURLAndMasksSnapshotSignature(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{
		"model":"happywan-720p",
		"input":{"prompt":"animate","media":[{"type":"reference_video","url":"https://example.com/clip.mp4?x-oss-signature=private"}]},
		"parameters":{"duration":5,"resolution":"720P","reference_task_type":"reference"}
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	info := testRelayInfo()
	c.Set("model_mapping", `{"happywan-720p":"happywan"}`)
	adaptor := &TaskAdaptor{}
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	info.IsModelMapped = true
	info.UpstreamModelName = "happywan"
	body, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	outbound, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Contains(t, string(outbound), "x-oss-signature=private")
	assert.Contains(t, string(outbound), `"reference_task_type":"reference"`)
	assert.NotContains(t, string(outbound), "prompt_extend")
	snapshot := common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody)
	assert.Contains(t, snapshot, "x-oss-signature=")
	assert.NotContains(t, snapshot, "private")
}

type aliMockStorageDriver struct {
	objects     map[string][]byte
	putCount    int
	failPut     bool
	failPresign bool
	presignURL  string
}

func (d *aliMockStorageDriver) PutObject(_ context.Context, objectKey, _ string, _ int64, body io.Reader) (string, error) {
	d.putCount++
	if d.failPut {
		return "", errors.New("mock oss put failed")
	}
	payload, err := io.ReadAll(body)
	if err != nil {
		return "", err
	}
	d.objects[objectKey] = payload
	return fmt.Sprintf("etag-%d", d.putCount), nil
}

func (d *aliMockStorageDriver) GetObject(_ context.Context, objectKey string) (io.ReadCloser, error) {
	payload, ok := d.objects[objectKey]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(payload)), nil
}

func (d *aliMockStorageDriver) PresignGet(_ context.Context, objectKey string, ttl time.Duration, _ ...storageService.ObjectGetOptions) (string, error) {
	if d.failPresign {
		return "", errors.New("mock oss presign failed")
	}
	if d.presignURL != "" {
		return d.presignURL, nil
	}
	return fmt.Sprintf("https://private-bucket.oss-cn-hangzhou.aliyuncs.com/%s?x-oss-credential=fixture-oss-access-id/20261208/cn-hangzhou/oss/aliyun_v4_request&x-oss-signature=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef&x-oss-expires=%d",
		strings.TrimLeft(objectKey, "/"), int64(ttl/time.Second)), nil
}

func (d *aliMockStorageDriver) DeleteObject(_ context.Context, objectKey string) error {
	delete(d.objects, objectKey)
	return nil
}

func setupAliStorageTestEnv(t *testing.T, policyEnabled bool) (*gorm.DB, *aliMockStorageDriver) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.StorageProfile{},
		&model.StorageCredential{},
		&model.StoragePolicy{},
		&model.StorageObject{},
	))
	prevDB := model.DB
	prevDBType := common.MainDatabaseType()
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	driver := &aliMockStorageDriver{objects: make(map[string][]byte)}
	restoreDriver := storageService.SetObjectDriverFactoryForTest(func(*model.StorageProfile, *model.StorageCredential) (storageService.ObjectDriver, error) {
		return driver, nil
	})
	t.Cleanup(func() {
		restoreDriver()
		model.DB = prevDB
		common.SetMainDatabaseType(prevDBType)
	})

	profile := &model.StorageProfile{
		Name:         "ali-test-oss",
		ProviderType: model.StorageProviderAliyunOSS,
		Status:       model.StorageProfileStatusEnabled,
		Endpoint:     "https://oss-cn-hangzhou.aliyuncs.com",
		Region:       "cn-hangzhou",
		Bucket:       "private-bucket",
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

func TestAliOSSInputCompatibilityHeadersStagingAndErrors(t *testing.T) {
	videoDataURI := buildAliTestMP4DataURI(t, 1000, 3500, 1280, 720)
	pngDataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	rawMP3 := []byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02, 0x03, 0x04}
	audioMP3URI := "data:audio/mp3;base64," + base64.StdEncoding.EncodeToString(rawMP3)
	wavDataURI := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString([]byte("RIFF\x24\x00\x00\x00WAVEfmt "))

	newInfo := func(taskID string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			UserId:        7,
			RequestId:     "req-" + taskID,
			ChannelMeta:   &relaycommon.ChannelMeta{},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: taskID},
		}
	}

	t.Run("public HTTPS URL with long signature stays intact outbound while masked in snapshot without OSS upload", func(t *testing.T) {
		_, driver := setupAliStorageTestEnv(t, false) // OSS disabled
		longSig := strings.Repeat("a1b2c3d4", 8)      // 64 chars (longer than ***masked***)
		publicURL := "https://cdn.example.com/ref.mp4?x-oss-credential=LTAI-long-cred&x-oss-signature=" + longSig

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
			"model":"happywan",
			"input":{"prompt":"p","media":[{"type":"reference_video","url":%q}]},
			"parameters":{"duration":5,"resolution":"720P"}
		}`, publicURL)))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := newInfo("task_public_sig")
		adaptor := &TaskAdaptor{apiKey: "ali-key"}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
		reader, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound, err := io.ReadAll(reader)
		require.NoError(t, err)

		assert.Zero(t, driver.putCount, "public HTTPS URL must never upload to OSS")
		assert.Equal(t, publicURL, gjson.GetBytes(outbound, "input.media.0.url").String(), "outbound body must not be mutated by snapshot masking")

		req := httptest.NewRequest(http.MethodPost, "https://dashscope.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis", nil)
		require.NoError(t, adaptor.BuildRequestHeader(c, req, info))
		assert.Empty(t, req.Header.Get("X-DashScope-OssResourceResolve"), "must not set OssResourceResolve without oss:// input")

		snapshot := common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody)
		assert.NotContains(t, snapshot, longSig)
		assert.NotContains(t, snapshot, "LTAI-long-cred")
		assert.False(t, common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted))
	})

	t.Run("oss://dashscope-instant URI passes through verbatim and sets X-DashScope-OssResourceResolve header", func(t *testing.T) {
		_, driver := setupAliStorageTestEnv(t, false) // OSS disabled
		ossURI := "oss://dashscope-instant/2026-12-08/clip.mp4"

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
			"model":"wan3.0-video",
			"input":{"prompt":"p","media":[{"type":"reference_video","url":%q}]},
			"parameters":{"duration":5,"resolution":"720P"}
		}`, ossURI)))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := newInfo("task_oss_passthrough")
		adaptor := &TaskAdaptor{apiKey: "ali-key"}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
		reader, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound, err := io.ReadAll(reader)
		require.NoError(t, err)

		assert.Zero(t, driver.putCount)
		assert.Equal(t, ossURI, gjson.GetBytes(outbound, "input.media.0.url").String())

		req := httptest.NewRequest(http.MethodPost, "https://dashscope.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis", nil)
		require.NoError(t, adaptor.BuildRequestHeader(c, req, info))
		assert.Equal(t, "enable", req.Header.Get("X-DashScope-OssResourceResolve"))
	})

	t.Run("wan3 stages video and audio base64 (including input.audio_url) while keeping image base64 direct; retry reuses cache", func(t *testing.T) {
		_, driver := setupAliStorageTestEnv(t, true)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
			"model":"wan3.0-video",
			"input":{"prompt":"p","media":[
				{"type":"first_frame","url":%q},
				{"type":"reference_video","url":%q},
				{"type":"reference_audio","url":%q}
			]},
			"parameters":{"duration":5,"resolution":"720P"}
		}`, pngDataURI, videoDataURI, audioMP3URI)))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := newInfo("task_wan3_stage")
		adaptor := &TaskAdaptor{apiKey: "ali-key"}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
		reader1, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound1, err := io.ReadAll(reader1)
		require.NoError(t, err)

		assert.Equal(t, 2, driver.putCount)
		assert.Equal(t, pngDataURI, gjson.GetBytes(outbound1, "input.media.0.url").String())
		stagedVideoURL := gjson.GetBytes(outbound1, "input.media.1.url").String()
		stagedAudioURL := gjson.GetBytes(outbound1, "input.media.2.url").String()
		assert.NoError(t, storageService.ValidateSignedHTTPSURL(stagedVideoURL))
		assert.NoError(t, storageService.ValidateSignedHTTPSURL(stagedAudioURL))
		assert.Contains(t, stagedVideoURL, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
		assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyTemporaryMediaConverted))
		assert.Equal(t, 2, common.GetContextKeyInt(c, constant.ContextKeyTemporaryMediaConvertedCount))

		snapshot := common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody)
		assert.NotContains(t, snapshot, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
		assert.NotContains(t, snapshot, "fixture-oss-access-id")
		assert.Contains(t, snapshot, "https://private-bucket.oss-cn-hangzhou.aliyuncs.com/")

		// Second BuildRequestBody reuses cached staged body without re-uploading
		reader2, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound2, err := io.ReadAll(reader2)
		require.NoError(t, err)
		assert.Equal(t, 2, driver.putCount)
		assert.Equal(t, string(outbound1), string(outbound2))
	})

	t.Run("happywan passes through audio and image base64 directly even when OSS is disabled", func(t *testing.T) {
		_, driver := setupAliStorageTestEnv(t, false) // OSS disabled
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
			"model":"happywan",
			"input":{"prompt":"p","media":[
				{"type":"reference_image","url":%q},
				{"type":"reference_audio","url":%q}
			]},
			"parameters":{"duration":5,"resolution":"720P"}
		}`, pngDataURI, wavDataURI)))
		c.Request.Header.Set("Content-Type", "application/json")
		t.Cleanup(func() { common.CleanupBodyStorage(c) })

		info := newInfo("task_hw_direct")
		adaptor := &TaskAdaptor{apiKey: "ali-key"}
		require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
		reader, err := adaptor.BuildRequestBody(c, info)
		require.NoError(t, err)
		outbound, err := io.ReadAll(reader)
		require.NoError(t, err)

		assert.Zero(t, driver.putCount)
		assert.Equal(t, pngDataURI, gjson.GetBytes(outbound, "input.media.0.url").String())
		assert.Equal(t, wavDataURI, gjson.GetBytes(outbound, "input.media.1.url").String())
	})

	t.Run("legacy input.audio_url base64 stages on wan3 and passes through on happywan", func(t *testing.T) {
		_, driver := setupAliStorageTestEnv(t, true)
		for _, tc := range []struct {
			model      string
			wantStaged bool
		}{
			{model: "wan3.0-video", wantStaged: true},
			{model: "happywan", wantStaged: false},
		} {
			beforePuts := driver.putCount
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
				"model":%q,
				"input":{"prompt":"p","audio_url":%q},
				"parameters":{"duration":5,"resolution":"720P"}
			}`, tc.model, audioMP3URI)))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })

			info := newInfo("task_audio_alias_" + tc.model)
			adaptor := &TaskAdaptor{apiKey: "ali-key"}
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
			reader, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			outbound, err := io.ReadAll(reader)
			require.NoError(t, err)

			assert.Equal(t, "reference_audio", gjson.GetBytes(outbound, "input.media.0.type").String())
			gotURL := gjson.GetBytes(outbound, "input.media.0.url").String()
			if tc.wantStaged {
				assert.Equal(t, beforePuts+1, driver.putCount)
				assert.NoError(t, storageService.ValidateSignedHTTPSURL(gotURL))
			} else {
				assert.Equal(t, beforePuts, driver.putCount)
				assert.Equal(t, audioMP3URI, gotURL)
			}
		}
	})

	t.Run("OSS disabled, upload failure, presign failure, and invalid signed URL return explicit non-retriable errors", func(t *testing.T) {
		cases := []struct {
			name        string
			enabled     bool
			failPut     bool
			failPresign bool
			presignURL  string
			wantStatus  int
			wantCode    string
		}{
			{
				name:       "policy disabled",
				enabled:    false,
				wantStatus: http.StatusServiceUnavailable,
				wantCode:   "base64_staging_unavailable",
			},
			{
				name:       "upload failed",
				enabled:    true,
				failPut:    true,
				wantStatus: http.StatusBadGateway,
				wantCode:   "base64_staging_failed",
			},
			{
				name:        "presign failed",
				enabled:     true,
				failPresign: true,
				wantStatus:  http.StatusBadGateway,
				wantCode:    "base64_staging_failed",
			},
			{
				name:       "non-https presign URL",
				enabled:    true,
				presignURL: "http://private-bucket.oss-cn-hangzhou.aliyuncs.com/a.mp4?x-oss-signature=abc",
				wantStatus: http.StatusBadGateway,
				wantCode:   "base64_staging_failed",
			},
			{
				name:       "unsigned https presign URL",
				enabled:    true,
				presignURL: "https://private-bucket.oss-cn-hangzhou.aliyuncs.com/a.mp4",
				wantStatus: http.StatusBadGateway,
				wantCode:   "base64_staging_failed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, driver := setupAliStorageTestEnv(t, tc.enabled)
				driver.failPut = tc.failPut
				driver.failPresign = tc.failPresign
				driver.presignURL = tc.presignURL

				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{
					"model":"happywan",
					"input":{"prompt":"p","media":[{"type":"reference_video","url":%q}]},
					"parameters":{"duration":5,"resolution":"720P"}
				}`, videoDataURI)))
				c.Request.Header.Set("Content-Type", "application/json")
				t.Cleanup(func() { common.CleanupBodyStorage(c) })

				info := newInfo("task_err_" + strings.ReplaceAll(tc.name, " ", "_"))
				adaptor := &TaskAdaptor{apiKey: "ali-key"}
				require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
				_, err := adaptor.BuildRequestBody(c, info)
				require.Error(t, err)

				var statusErr interface{ HTTPStatusCode() int }
				require.ErrorAs(t, err, &statusErr)
				assert.Equal(t, tc.wantStatus, statusErr.HTTPStatusCode())

				var codedErr interface{ ErrorCode() string }
				require.ErrorAs(t, err, &codedErr)
				assert.Equal(t, tc.wantCode, codedErr.ErrorCode())

				var noRetryErr interface{ ShouldSkipRetry() bool }
				require.ErrorAs(t, err, &noRetryErr)
				assert.True(t, noRetryErr.ShouldSkipRetry())
			})
		}
	})
}
