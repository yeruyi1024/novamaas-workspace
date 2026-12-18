package wan3common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBodyMergePriorityAndExplicitZeroValues(t *testing.T) {
	body := []byte(`{
		"model": "wan3.0-video-720p",
		"prompt": "flat prompt",
		"duration": 5,
		"resolution": "480P",
		"ratio": "16:9",
		"audio": true,
		"seed": 42,
		"parameters": {
			"duration": 10,
			"resolution": "720P",
			"audio": "false",
			"seed": 0
		},
		"input": {
			"prompt": "official prompt"
		},
		"metadata": {
			"input": {"prompt": "meta prompt"},
			"parameters": {"duration": 15, "ratio": "9:16"}
		}
	}`)

	parsed, err := ParseBody(body, "wan3.0-video-720p", "wan3.0-video-720p")
	require.Nil(t, err)
	assert.Equal(t, "meta prompt", parsed.Prompt)
	assert.Equal(t, 15, parsed.EffectiveDuration())
	assert.Equal(t, "720P", parsed.Resolution)
	assert.Equal(t, "9:16", parsed.Ratio)
	require.NotNil(t, parsed.Audio)
	assert.False(t, bool(*parsed.Audio))
	require.NotNil(t, parsed.Seed)
	assert.Equal(t, 0, *parsed.Seed)
	assert.Nil(t, parsed.PromptExtend)
	assert.Nil(t, parsed.Watermark)
}

func TestParseBodyRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"auto duration -1", `{"model":"wan3.0-video-720p","parameters":{"duration":-1},"input":{"prompt":"hi"}}`},
		{"zero duration", `{"model":"wan3.0-video-720p","parameters":{"duration":0},"input":{"prompt":"hi"}}`},
		{"float duration", `{"model":"wan3.0-video-720p","parameters":{"duration":5.5},"input":{"prompt":"hi"}}`},
		{"conflicting duration and seconds", `{"model":"wan3.0-video-720p","duration":5,"seconds":10,"prompt":"hi"}`},
		{"duration over 30", `{"model":"wan3.0-video-720p","parameters":{"duration":31},"input":{"prompt":"hi"}}`},
		{"seed overflow", `{"model":"wan3.0-video-720p","parameters":{"seed":2147483648},"input":{"prompt":"hi"}}`},
		{"invalid size", `{"model":"wan3.0-video-720p","size":"0x0","prompt":"hi"}`},
		{"null input object", `{"model":"wan3.0-video-720p","input":null}`},
		{"model override via metadata", `{"model":"wan3.0-video-480p","metadata":{"model":"wan3.0-video-1080p"},"prompt":"hi"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseBody([]byte(tc.body), "wan3.0-video-720p", "wan3.0-video-720p")
			require.NotNil(t, err)
		})
	}
}

func TestParseSizeSpecialMappings(t *testing.T) {
	cases := []struct {
		raw       string
		wantRes   string
		wantRatio string
	}{
		{"720p", "720P", ""},
		{"1280x720", "720P", "16:9"},
		{"832*480", "480P", "16:9"},
		{"480*832", "480P", "9:16"},
		{"1088*832", "720P", "4:3"},
		{"1248*1632", "1080P", "3:4"},
	}
	for _, tc := range cases {
		res, ratio, err := ParseSize(tc.raw)
		require.NoError(t, err)
		assert.Equal(t, tc.wantRes, res)
		assert.Equal(t, tc.wantRatio, ratio)
	}
}

func TestParseBodyWithOptionsAutoDurationAndVideoMedia(t *testing.T) {
	body := []byte(`{
		"model": "happywan",
		"input": {
			"prompt": "extend motion",
			"media": [
				{"type": "reference_image", "url": "https://example.com/a.png"},
				{"type": "reference_video", "url": "https://example.com/ref.mp4"}
			]
		},
		"parameters": {
			"duration": -1,
			"resolution": "1280x720"
		}
	}`)

	_, defaultErr := ParseBody(body, "happywan", "happywan")
	require.NotNil(t, defaultErr, "default parser must continue rejecting auto duration -1")

	parsed, err := ParseBodyWithOptions(body, "happywan", "happywan", ParseOptions{AllowAutoDuration: true})
	require.Nil(t, err)
	assert.True(t, parsed.IsAutoDuration())
	assert.Equal(t, -1, parsed.EffectiveDuration())
	assert.Equal(t, "720P", parsed.Resolution)
	assert.True(t, parsed.HasInputVideo())
	require.Len(t, parsed.InputVideoItems(), 1)
	assert.Equal(t, "https://example.com/ref.mp4", parsed.InputVideoItems()[0].URL)
}

func TestHappyWanEditRequiresReferenceAndAutomaticDuration(t *testing.T) {
	opts := ParseOptions{AllowAutoDuration: true}
	parsed, e := ParseBodyWithOptions([]byte(`{"model":"happywan","input":{"media":[{"type":"reference_video","url":"https://media.example.com/v.mp4"}]},"parameters":{"reference_task_type":"edit","output_format":"mov"}}`), "happywan", "happywan", opts)
	require.Nil(t, e)
	assert.Equal(t, -1, parsed.EffectiveDuration())
	assert.Equal(t, "adaptive", parsed.Ratio)
	assert.Equal(t, "mov", parsed.OutputFormat)
	_, e = ParseBodyWithOptions([]byte(`{"model":"happywan","prompt":"boat","reference_task_type":"extend"}`), "happywan", "happywan", opts)
	require.NotNil(t, e)
}

func TestHappyWanDynamicRange(t *testing.T) {
	const prime = "happywan-prime"
	p, err := ParseBody([]byte(`{"model":"happywan-prime","size":"3840x2160","metadata":{"parameters":{"dynamic_range":"hdr"}}}`), prime, prime)
	require.Nil(t, err)
	assert.Equal(t, "4K", p.Resolution)
	assert.Equal(t, "hdr", p.DynamicRange)
	for _, params := range []string{`{"resolution":"720P","dynamic_range":"hdr"}`, `{"resolution":"4K","output_format":"mov"}`, `{"ratio":"UHD"}`, `{"dynamic_range":"unknown"}`} {
		_, err := ParseBody([]byte(`{"model":"happywan-prime","parameters":`+params+`}`), prime, prime)
		require.NotNil(t, err, params)
	}
}
