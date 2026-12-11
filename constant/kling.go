package constant

import "strings"

const (
	Kling4EndpointTextToVideo  = "text-to-video"
	Kling4EndpointImageToVideo = "image-to-video"
	Kling4EndpointOmniVideo    = "omni-video"

	ContextKeyKlingLegacyV1Route = "kling_legacy_v1_route"
)

// ParseKling4NativeSubmitPath parses Kling 4.0 native submit routes:
//   - /text-to-video/:model, /image-to-video/:model, /omni-video/:model
//   - /kling/text-to-video/:model, /kling/image-to-video/:model, /kling/omni-video/:model
func ParseKling4NativeSubmitPath(path string) (endpoint string, model string, ok bool) {
	trimmed := strings.TrimPrefix(path, "/kling")
	for _, ep := range []string{Kling4EndpointTextToVideo, Kling4EndpointImageToVideo, Kling4EndpointOmniVideo} {
		prefix := "/" + ep + "/"
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			if rest != "" && !strings.Contains(rest, "/") {
				return ep, rest, true
			}
		}
	}
	return "", "", false
}

// IsKling4NativeSubmitPath reports whether path is a Kling 4.0 native submit route.
func IsKling4NativeSubmitPath(path string) bool {
	_, _, ok := ParseKling4NativeSubmitPath(path)
	return ok
}

// IsKling4NativeQueryPath reports whether path is a Kling 4.0 native task query route.
func IsKling4NativeQueryPath(path string) bool {
	return path == "/tasks" || path == "/kling/tasks"
}

// KlingChannelMatchesPath restricts Kling 4.0 native submit routes to ChannelTypeKling
// while allowing ChannelTypeKling to continue serving /v1/videos, /v1/video/generations,
// and legacy /kling/v1/... endpoints.
func KlingChannelMatchesPath(channelType int, path string) bool {
	if path == "" {
		return true
	}
	if IsKling4NativeSubmitPath(path) {
		return channelType == ChannelTypeKling
	}
	return true
}
