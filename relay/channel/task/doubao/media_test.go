package doubao

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSeedanceMediaCapabilities(t *testing.T) {
	a := TaskAdaptor{}
	p := b.MediaPricing{Mode: b.MediaTokens}
	for _, tc := range []struct {
		name, res string
		valid     bool
	}{
		{"2-0", "4k", true}, {"2-0-fast-260128", "1080p", false}, {"2-0-mini", "480p", true},
		{"2-5-260628", "4k", true}, {"2-5-flash", "720p", true}, {"2-5-flash", "4k", false},
		{"2-6", "480p", false}, {"2-6", "4k", true}, {"2-6-flash", "1080p", true}, {"2-6-flash", "4k", false},
	} {
		name := "doubao-seedance-" + tc.name
		raw := fmt.Sprintf(`{"model":%q,"content":[{"type":"text","text":"a"}],"duration":-1,"resolution":%q}`, name, tc.res)
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: name}}
		u, err := a.MediaReservation(nil, info, p, []byte(raw))
		if !tc.valid {
			require.Error(t, err, tc)
			continue
		}
		require.NoError(t, err, tc)
		assert.Positive(t, u.Tokens)
		assert.Equal(t, strings.ToUpper(tc.res), u.Resolution)
	}
}

func TestSeedanceConvertedEditAndTerminal(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/video/generations", strings.NewReader(`{"model":"doubao-seedance-2-5","prompt":"edit","resolution":"4k","duration":-1,"metadata":{"omni_reference_task_type":"edit","generate_audio":false,"content":[{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.org/ref.mp4"}}]}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	p := b.MediaPricing{Mode: b.MediaTokens}
	info := &relaycommon.RelayInfo{OriginModelName: "doubao-seedance-2-5", MediaPricing: &p, ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	a := TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "false", gjson.GetBytes(body, "generate_audio").Raw)
	assert.Equal(t, "edit", gjson.GetBytes(body, "omni_reference_task_type").String())
	assert.Equal(t, "-1", gjson.GetBytes(body, "duration").Raw)
	usage, err := a.MediaReservation(c, info, p, body)
	require.NoError(t, err)
	assert.True(t, *usage.Reference)
	assert.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
	_, err = a.MediaReservation(c, info, p, []byte(strings.Replace(string(body), "-1", "5", 1)))
	require.Error(t, err)
	result, err := a.ParseTaskResult([]byte(`{"id":"cgt-1","model":"doubao-seedance-2-5","status":"succeeded","resolution":"4k","usage":{"completion_tokens":100000,"total_tokens":100000}}`))
	require.NoError(t, err)
	assert.Equal(t, "cgt-1", result.TaskID)
	assert.Equal(t, "4K", result.VideoUsage.Resolution)
	assert.Equal(t, 100000, result.CompletionTokens)
}

func TestSeedanceTaskLabelsDoNotChangeVideoReferencePricing(t *testing.T) {
	const name = "doubao-seedance-2-6-flash"
	for _, tc := range []struct{ action, content string }{
		{constant.TaskActionTextGenerate, `{"type":"text","text":"boat"}`},
		{constant.TaskActionGenerate, `{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/start.png"}}`},
		{constant.TaskActionFirstTailGenerate, `{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/start.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.org/end.png"}}`},
		{constant.TaskActionReferenceGenerate, `{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.org/ref.png"}}`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: name}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			body := []byte(`{"model":"` + name + `","duration":5,"resolution":"1080p","content":[` + tc.content + `]}`)
			usage, err := (&TaskAdaptor{}).MediaReservation(nil, info, b.MediaPricing{Mode: b.MediaTokens}, body)
			require.NoError(t, err)
			assert.Equal(t, tc.action, info.Action)
			require.NotNil(t, usage.Reference)
			assert.False(t, *usage.Reference)
		})
	}
}
