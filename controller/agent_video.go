package controller

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Convert only authenticated Agent submissions. The native endpoints retain
// their own validation and never accept this compatibility envelope directly.
func normalizeAgentVideo(c *gin.Context, body []byte) error {
	channel := c.GetInt("agent_transport")
	if channel != constant.ChannelTypeVolcNative && channel != constant.ChannelTypeAli && channel != constant.ChannelTypeDoubaoVideo {
		return nil
	}
	var input map[string]any
	if err := common.Unmarshal(body, &input); err != nil {
		return errors.New("expected a JSON video request")
	}
	metadata, _ := input["metadata"].(map[string]any)
	params, _ := metadata["parameters"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	if v, exists := params["count"]; exists && v != float64(1) {
		return errors.New("this video endpoint generates one video per request")
	}
	delete(params, "count")
	if ratio, ok := params["aspect_ratio"]; ok {
		params["ratio"] = ratio
		delete(params, "aspect_ratio")
	}
	if extra, ok := params["provider_options"].(map[string]any); ok {
		for k, v := range extra {
			switch k {
			case "watermark", "return_last_frame", "camera_fixed", "seed", "audio", "reference_task_type", "output_format", "prompt_extend", "negative_prompt":
				if _, conflict := params[k]; conflict {
					return fmt.Errorf("duplicate parameter %s", k)
				}
				params[k] = v
			default:
				return fmt.Errorf("unsupported provider option %s", k)
			}
		}
		delete(params, "provider_options")
	}
	media, ok := params["media"].([]any)
	if !ok && params["media"] != nil {
		return errors.New("invalid media")
	}
	delete(params, "media")
	content := []any{}
	if text, ok := input["prompt"].(string); ok && text != "" {
		content = append(content, gin.H{"type": "text", "text": text})
	}
	wanMedia := []any{}
	for _, item := range media {
		ref, _ := item.(map[string]any)
		role, _ := ref["role"].(string)
		source, _ := ref["url"].(string)
		kind := map[string]string{"first_frame": "image", "last_frame": "image", "reference_image": "image", "reference_audio": "audio", "reference_video": "video"}[role]
		if kind == "" || source == "" {
			return errors.New("media must include role and url")
		}
		field := kind + "_url"
		content = append(content, gin.H{"role": role, "type": field, field: gin.H{"url": source}})
		wanMedia = append(wanMedia, gin.H{"type": role, "url": source})
	}
	if channel == constant.ChannelTypeAli {
		if metadata == nil {
			metadata = map[string]any{}
		}
		if len(media) > 0 {
			metadata["input"] = gin.H{"media": wanMedia}
		}
		metadata["parameters"] = params
		input["metadata"] = metadata
	} else {
		native := map[string]any{"model": input["model"], "content": content}
		if size, ok := input["size"].(string); ok && size != "" {
			resolution, ratio, e := wan3common.ParseSize(size)
			if e != nil {
				return e
			}
			native["resolution"] = strings.ToLower(resolution)
			native["ratio"] = ratio
		}
		for k, v := range params {
			switch k {
			case "ratio", "resolution", "seed", "camera_fixed", "return_last_frame", "watermark":
				native[k] = v
			case "audio":
				native["generate_audio"] = v
			default:
				return fmt.Errorf("unsupported video parameter %s", k)
			}
		}
		if sec, ok := input["seconds"]; ok {
			duration, e := strconv.Atoi(fmt.Sprint(sec))
			if e != nil || duration < 1 || duration > relaycommon.MaxTaskDurationSeconds {
				return errors.New("invalid seconds")
			}
			native["duration"] = duration
		}
		if channel == constant.ChannelTypeVolcNative {
			input = native
		} else {
			delete(native, "model")
			input["metadata"] = native
		}
	}
	converted, e := common.Marshal(input)
	if e != nil {
		return e
	}
	storage, e := common.CreateBodyStorage(converted)
	if e != nil {
		return e
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, storage)
	c.Request.Body = io.NopCloser(storage)
	c.Request.ContentLength = int64(len(converted))
	return nil
}
