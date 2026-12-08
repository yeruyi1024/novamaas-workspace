package storage

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
)

func findAliMediaDataURIContainers(body []byte) ([]mediaContainer, error) {
	modelName := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "model").String()))
	isHappyWan := strings.HasPrefix(modelName, "happywan")
	var containers []mediaContainer
	for i, item := range gjson.GetBytes(body, "input.media").Array() {
		value := strings.TrimSpace(item.Get("url").String())
		if !strings.HasPrefix(strings.ToLower(value), "data:") {
			continue
		}
		mediaType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
		var kind string
		switch {
		case isAliVideoMediaType(mediaType):
			kind = "video_url"
		case IsAliAudioMediaType(mediaType):
			if isHappyWan {
				continue
			}
			kind = "audio_url"
		case mediaType == "file" || mediaType == "link":
			return nil, &RequestError{
				StatusCode: http.StatusBadRequest,
				Err:        fmt.Errorf("input.media[%d] requires a URL for this media type", i),
			}
		default:
			continue
		}
		containers = append(containers, mediaContainer{
			jsonPath:  fmt.Sprintf("input.media.%d.url", i),
			mediaType: kind,
			dataURI:   value,
		})
	}
	return containers, nil
}

func isAliVideoMediaType(mediaType string) bool {
	return mediaType == "reference_video" ||
		mediaType == "video" ||
		strings.HasSuffix(mediaType, "_video") ||
		strings.HasPrefix(mediaType, "video_") ||
		strings.HasSuffix(mediaType, "_clip")
}

func IsAliAudioMediaType(mediaType string) bool {
	return mediaType == "reference_audio" ||
		mediaType == "driving_audio" ||
		mediaType == "audio" ||
		strings.HasSuffix(mediaType, "_audio") ||
		strings.HasPrefix(mediaType, "audio_")
}
