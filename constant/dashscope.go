package constant

const (
	DashScopeQueryConcurrency              = 4
	TaskPlatformDashScope     TaskPlatform = "dashscope-video"
	DashScopeVideoPath                     = "/api/v1/services/aigc/video-generation/video-synthesis"
	DashScopeTasksPath                     = "/api/v1/tasks/"
)

func DashScopeChannelMatchesPath(channelType int, path string) bool {
	return path != DashScopeVideoPath || channelType == ChannelTypeAli || channelType == ChannelTypeBGWHCM
}
