package middleware

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
)

func TestChannelSupportsRequestPathBGWHCMOnlyAllowsVideoSubmitRoutes(t *testing.T) {
	ch := &model.Channel{Type: constant.ChannelTypeBGWHCM}

	assert.True(t, channelSupportsRequestPath(ch, "/v1/videos", "wan3.0-video-720p"))
	assert.True(t, channelSupportsRequestPath(ch, "/v1/video/generations", "wan3.0-video-720p"))

	assert.False(t, channelSupportsRequestPath(ch, "/v1/chat/completions", "wan3.0-video-720p"))
	assert.False(t, channelSupportsRequestPath(ch, "/v1/responses", "wan3.0-video-720p"))
	assert.False(t, channelSupportsRequestPath(ch, "/v1/images/generations", "wan3.0-video-720p"))
	assert.False(t, channelSupportsRequestPath(ch, "/v1/videos/task_1/remix", "wan3.0-video-720p"))
	assert.False(t, channelSupportsRequestPath(ch, "/api/v3/contents/generations/tasks", "wan3.0-video-720p"))
}
