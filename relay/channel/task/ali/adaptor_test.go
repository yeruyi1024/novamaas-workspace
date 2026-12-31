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
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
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
			"output_video_duration": 6.45,
			"input_video_duration": 4.35,
			"fps": 30,
			"ratio": "16:9"
		}
	}`)

	result, err := adaptor.ParseTaskResult(responseBody)

	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://example.com/video.mp4", result.Url)
	require.NotNil(t, result.VideoUsage)
	assert.InDelta(t, 6.45, result.VideoUsage.OutputVideoSeconds, 1e-6)
	assert.InDelta(t, 4.35, result.VideoUsage.InputVideoSeconds, 1e-6)
	assert.Equal(t, "720P", result.VideoUsage.Resolution)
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

func aliVideoRequest(t *testing.T, modelName, input, parameters string) (*gin.Context, *relaycommon.RelayInfo, *TaskAdaptor) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := fmt.Sprintf(`{"model":%q,"input":{"prompt":"reference",%s},"parameters":{%s}}`, modelName, input, parameters)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	info := testRelayInfo()
	info.UserId = 7
	info.TaskRelayInfo.PublicTaskID = "test-" + common.GetUUID()
	return c, info, &TaskAdaptor{apiKey: "fixture-key"}
}

func TestAliHappyWanAndVideoPerSecondBillingEstimate(t *testing.T) {
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	oldModes := settings.BillingMode
	t.Cleanup(func() { settings.BillingMode = oldModes })
	settings.BillingMode = map[string]string{"happywan": billing_setting.BillingModeVideoPerSecond, "next-video": billing_setting.BillingModeVideoPerSecond}
	rate := billing_setting.VideoPerSecondRate{OutputPricePerSecond: .10, InputVideoPricePerSecond: .04}
	video := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(testmedia.MP4(1000, 4350, 0, 1280, 720, false, 0))
	for _, tc := range []struct {
		name, media, model, parameters, mapping, resolution, source, errorCode string
		reserve, probed, output                                                float64
	}{
		{name: "configured custom model reserves 45s independently of input", model: "next-video", media: video, parameters: `"duration":-1,"resolution":"720P"`, resolution: "720P", reserve: 4.35, probed: 4.35, output: 45, source: "probed_input_media"},
		{name: "auto probes fractional media", model: "happywan", media: video, parameters: `"duration":-1,"resolution":"1080P"`, resolution: "1080P", reserve: 4.35, probed: 4.35, output: 45, source: "probed_input_media"},
		{name: "OSS holds conservative reserve", model: "happywan", media: "oss://dashscope-instant/ref.mp4", resolution: "720P", reserve: 45, output: 5, source: "oss_conservative_reserve"},
		{name: "unreadable video is rejected", model: "happywan", media: "data:video/mp4;base64,bm90LWEtdmlkZW8=", errorCode: "invalid_input_video"},
		{name: "alias cannot use cheap rate for actual tier", model: "wan3.0-video-480p", media: video, mapping: `{"wan3.0-video-480p":"wan3.0-video"}`, errorCode: "video_pricing_resolution_not_configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parameters := tc.parameters
			if parameters == "" {
				parameters = `"duration":5`
			}
			c, info, adaptor := aliVideoRequest(t, tc.model, fmt.Sprintf(`"media":[{"type":"reference_video","url":%q}]`, tc.media), parameters)
			c.Set("model_mapping", tc.mapping)
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
			snapshot := &billing_setting.VideoPricingSnapshot{Rates: map[string]billing_setting.VideoPerSecondRate{"720P": rate, "1080P": rate}}
			if tc.mapping != "" {
				snapshot.Rates = map[string]billing_setting.VideoPerSecondRate{"480P": rate}
			}
			est, err := adaptor.EstimateVideoPerSecondBilling(c, info, snapshot)
			if tc.errorCode != "" {
				require.NotNil(t, err)
				assert.Equal(t, tc.errorCode, err.Code)
				return
			}
			require.Nil(t, err)
			assert.Equal(t, tc.resolution, est.SentResolution)
			assert.Equal(t, tc.source, est.InputDurationSource)
			assert.InDelta(t, tc.probed, est.ProbedInputVideoSeconds, 1e-6)
			assert.InDelta(t, tc.reserve, est.PreConsumeInputSeconds, 1e-6)
			assert.InDelta(t, tc.output, est.PreConsumeOutputSeconds, 1e-6)
		})
	}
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
	video := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(testmedia.MP4(1000, 3500, 0, 1280, 720, false, 0))
	image := "data:image/png;base64,iVBORw0KGgo="
	audio := "data:audio/mp3;base64,//uQAAECAwQ="
	const signature = "customer-fixture-signature"
	public := "https://cdn.example.com/ref.mp4?x-oss-signature=" + signature
	oss := "oss://dashscope-instant/ref.mp4"
	for _, tc := range []struct {
		name, model, input, header string
		direct                     map[string]string
		staged                     []string
	}{
		{name: "public URL", model: "happywan", input: fmt.Sprintf(`"media":[{"type":"reference_video","url":%q}]`, public), direct: map[string]string{"0": public}},
		{name: "provider OSS", model: "wan3.0-video", input: fmt.Sprintf(`"media":[{"type":"reference_video","url":%q}]`, oss), direct: map[string]string{"0": oss}, header: "enable"},
		{name: "Wan stages video and audio", model: "wan3.0-video", input: fmt.Sprintf(`"media":[{"type":"reference_image","url":%q},{"type":"reference_video","url":%q},{"type":"reference_audio","url":%q}]`, image, video, audio), direct: map[string]string{"0": image}, staged: []string{"1", "2"}},
		{name: "HappyWan preserves image and audio", model: "happywan", input: fmt.Sprintf(`"media":[{"type":"reference_image","url":%q},{"type":"reference_audio","url":%q}]`, image, audio), direct: map[string]string{"0": image, "1": audio}},
		{name: "legacy Wan audio", model: "wan3.0-video", input: fmt.Sprintf(`"audio_url":%q`, audio), staged: []string{"0"}},
		{name: "legacy HappyWan audio", model: "happywan", input: fmt.Sprintf(`"audio_url":%q`, audio), direct: map[string]string{"0": audio}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, driver := setupAliStorageTestEnv(t, len(tc.staged) > 0)
			c, info, adaptor := aliVideoRequest(t, tc.model, tc.input, `"duration":5,"resolution":"720P"`)
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
			reader, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			for index, want := range tc.direct {
				assert.Equal(t, want, gjson.GetBytes(body, "input.media."+index+".url").String())
			}
			for _, index := range tc.staged {
				assert.NoError(t, storageService.ValidateSignedHTTPSURL(gjson.GetBytes(body, "input.media."+index+".url").String()))
			}
			req := httptest.NewRequest(http.MethodPost, "https://dashscope.example.test", nil)
			require.NoError(t, adaptor.BuildRequestHeader(c, req, info))
			assert.Equal(t, tc.header, req.Header.Get("X-DashScope-OssResourceResolve"))
			snapshot := common.GetContextKeyString(c, constant.ContextKeyVideoTaskUpstreamRequestBody)
			assert.NotContains(t, snapshot, signature)
			assert.NotContains(t, snapshot, "fixture-oss-access-id")
			assert.Equal(t, len(tc.staged), driver.putCount)
			_, err = adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			assert.Equal(t, len(tc.staged), driver.putCount, "retry reuses staged media")
		})
	}

	for _, tc := range []struct {
		name, url   string
		enabled     bool
		failPut     bool
		failPresign bool
		status      int
		code        string
	}{
		{name: "disabled", status: 503, code: "base64_staging_unavailable"},
		{name: "upload failed", enabled: true, failPut: true, status: 502, code: "base64_staging_failed"},
		{name: "presign failed", enabled: true, failPresign: true, status: 502, code: "base64_staging_failed"},
		{name: "unsigned URL", enabled: true, url: "https://bucket.example.test/ref.mp4", status: 502, code: "base64_staging_failed"},
		{name: "non-HTTPS URL", enabled: true, url: "http://bucket.example.test/ref.mp4?x-oss-signature=abc", status: 502, code: "base64_staging_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, driver := setupAliStorageTestEnv(t, tc.enabled)
			driver.failPut, driver.failPresign, driver.presignURL = tc.failPut, tc.failPresign, tc.url
			c, info, adaptor := aliVideoRequest(t, "happywan", fmt.Sprintf(`"media":[{"type":"reference_video","url":%q}]`, video), `"duration":5,"resolution":"720P"`)
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
			_, err := adaptor.BuildRequestBody(c, info)
			var stagingErr interface {
				HTTPStatusCode() int
				ErrorCode() string
				ShouldSkipRetry() bool
			}
			require.ErrorAs(t, err, &stagingErr)
			assert.Equal(t, tc.status, stagingErr.HTTPStatusCode())
			assert.Equal(t, tc.code, stagingErr.ErrorCode())
			assert.True(t, stagingErr.ShouldSkipRetry())
		})
	}
}

func TestHappyWanLookupCacheIsolation(t *testing.T) {
	service.InitHttpClient()
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") == "Bearer invalid" {
			w.WriteHeader(429)
			return
		}
		_, _ = io.WriteString(w, `{"output":{"task_id":"example","task_status":"RUNNING"}}`)
	}))
	defer upstream.Close()
	for i, key := range []string{"a", "a", "b", "invalid"} {
		resp, err := FetchDashScopeTask(upstream.URL, key, "example", "", true)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		if key == "invalid" {
			assert.Equal(t, 429, resp.StatusCode)
		} else {
			assert.Equal(t, "RUNNING", gjson.GetBytes(body, "output.task_status").String())
		}
		assert.EqualValues(t, []int{1, 1, 2, 3}[i], hits.Load())
	}
	// A 429 pauses queries for this credential, even for another task and
	// from the background worker. Other credentials remain independent.
	_, err := FetchDashScopeTask(upstream.URL+"/", "invalid", "other", "", false)
	require.ErrorIs(t, err, ErrQueryBusy)
	assert.EqualValues(t, 3, hits.Load())
	_, err = FetchDashScopeTask(upstream.URL, "a", "other", "", false)
	require.Error(t, err)
}

func TestKling45CompatibleFrameRequest(t *testing.T) {
	info := testRelayInfo()
	info.OriginModelName = constant.DashScopeKling45Preview
	info.UpstreamModelName = info.OriginModelName
	info.ChannelType = constant.ChannelTypeAli
	info.MediaPricing = &billing_setting.MediaPricing{Mode: billing_setting.MediaOutput}
	a := TaskAdaptor{}
	a.Init(info)
	for _, seconds := range []string{`"45"`, `46`, `3.5`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := fmt.Sprintf(`{"model":%q,"seconds":%s,"metadata":{"input":{"media":[{"type":"first_frame","url":"https://example.org/first.png"},{"type":"last_frame","url":"https://example.org/last.png"}]}}}`, info.OriginModelName, seconds)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
		err := a.ValidateRequestAndSetAction(c, info)
		if seconds != `"45"` {
			require.NotNil(t, err)
			continue
		}
		require.Nil(t, err)
		out, buildErr := a.BuildRequestBody(c, info)
		require.NoError(t, buildErr)
		raw, readErr := io.ReadAll(out)
		require.NoError(t, readErr)
		assert.Equal(t, "last_frame", gjson.GetBytes(raw, "input.media.1.type").String())
		assert.Equal(t, "45", gjson.GetBytes(raw, "parameters.duration").Raw)
	}
}
