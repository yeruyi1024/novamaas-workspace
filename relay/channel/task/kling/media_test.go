package kling

import (
	"github.com/QuantumNous/new-api/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"io"
	"testing"
)

func TestKling4MeteredHDRAndBillingDuration(t *testing.T) {
	info := newRelayInfo("https://api.klingai.com", "fake", "kling-4.0", "kling-4.0")
	info.MediaPricing = &b.MediaPricing{Mode: b.MediaBilled}
	a := TaskAdaptor{}
	a.Init(info)
	c, _ := newJSONContext(t, "POST", "/v1/videos", `{"model":"kling-4.0","prompt":"test","size":"3840x2160","duration":10,"metadata":{"settings":{"dynamic_range":"hdr"}}}`, "")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	r, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "4k", gjson.GetBytes(raw, "settings.resolution").String())
	usage, err := a.MediaReservation(c, info, *info.MediaPricing, raw)
	require.NoError(t, err)
	assert.True(t, *usage.HDR)
	assert.Equal(t, "4K", usage.Resolution)
	for _, settings := range []string{`{"resolution":"720p","dynamic_range":"hdr"}`, `{"resolution":"8k"}`} {
		var body map[string]any
		require.NoError(t, common.UnmarshalJsonStr(`{"settings":`+settings+`,"prompt":"t"}`, &body))
		_, err := inspectKling4Body("text-to-video", body, kling4ModelName)
		require.Error(t, err)
	}
	result, err := a.ParseTaskResultForTask("id1", []byte(`{"code":0,"data":[{"id":"id1","status":"succeeded","outputs":[{"type":"video","resolution":"4k","dynamic_range":"hdr","url":"https://example.org/video.mp4","duration":"10.04"}],"usage":{"input_duration":"5","output_duration":"10"},"billing":[{"list_price":999}]}]}`))
	require.NoError(t, err)
	require.NotNil(t, result.VideoUsage)
	assert.Equal(t, 10.04, result.VideoUsage.OutputVideoSeconds)
	assert.Equal(t, 10.0, result.VideoUsage.BillableOutputSeconds)
	assert.Equal(t, 20.0, result.VideoUsage.BilledSeconds)
	assert.Zero(t, result.TotalTokens)
}

func TestKlingFlashMetering(t *testing.T) {
	info := newRelayInfo("https://api.klingai.com", "fake", "kling-4.0-flash", "kling-4.0-flash")
	info.MediaPricing = &b.MediaPricing{Mode: b.MediaBilled}
	a := TaskAdaptor{}
	a.Init(info)
	for _, raw := range []string{`{"prompt":"a","settings":{"resolution":"1080p"}}`, `{"prompt":"a","settings":{"duration":21}}`} {
		c, _ := newJSONContext(t, "POST", "/text-to-video/kling-4.0-flash", raw, "")
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
	}
	raw := `{"contents":[{"type":"feature_video","url":"https://example.org/video.mp4"}],"settings":{"duration":10}}`
	c, _ := newJSONContext(t, "POST", "/omni-video/kling-4.0-flash", raw, "")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	u, err := a.MediaReservation(c, info, *info.MediaPricing, []byte(raw))
	require.NoError(t, err)
	assert.Equal(t, "720P", u.Resolution)
	assert.Equal(t, 30.0, u.BilledSeconds)
	assert.True(t, *u.Reference)
}

func TestKling45RequestLimits(t *testing.T) {
	const name = "kling-4.5-preview"
	info := newRelayInfo("https://example.org", "fake", name, name)
	a := TaskAdaptor{}
	a.Init(info)
	for _, body := range []string{
		`{"prompt":"test","settings":{"duration":46}}`,
		`{"prompt":"test","settings":{"duration":2}}`,
		`{"prompt":"test","settings":{"resolution":"720p"}}`,
		`{"prompt":"test","settings":{"dynamic_range":"hdr"}}`,
		`{"contents":[{"type":"last_frame","url":"x"}]}`,
		`{"contents":[{"type":"first_frame","url":"x"},{"type":"refer_image","id":"a","url":"y"}]}`,
		`{"draft_id":"x","seconds":3}`,
	} {
		c, _ := newJSONContext(t, "POST", "/v1/videos", `{"model":"`+name+`",`+body[1:], "")
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), body)
	}
	body := `{"prompt":"waves","settings":{"duration":45,"resolution":"1080p","aspect_ratio":"4:3"}}`
	c, _ := newJSONContext(t, "POST", "/text-to-video/"+name, body, "")
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	u, err := a.MediaReservation(c, info, b.MediaPricing{Mode: b.MediaOutput}, []byte(body))
	require.NoError(t, err)
	assert.Equal(t, 45.0, u.OutputSeconds)
	assert.Equal(t, "1080P", u.Resolution)
}
