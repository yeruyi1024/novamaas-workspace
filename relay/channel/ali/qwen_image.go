package ali

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func qwenImage3(model string) bool {
	return model == "qwen-image-3.5" || model == "qwen-image-3.0" || model == "qwen-image-3.0-pro"
}

func qwenImageTier(area int) string {
	if area <= 2250000 {
		return "1K"
	}
	return "2K"
}

func (a *Adaptor) MediaReservation(_ *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	var req struct {
		Model string `json:"model"`
		Input struct {
			Messages []struct {
				Role    string
				Content []AliMediaContent
			}
		} `json:"input"`
		Parameters AliImageParameters `json:"parameters"`
	}
	var empty relaycommon.MediaUsage
	if err := common.Unmarshal(body, &req); err != nil {
		return empty, err
	}
	if !qwenImage3(req.Model) || req.Model != info.UpstreamModelName || !isSyncImageModel(req.Model) || len(req.Input.Messages) != 1 || req.Input.Messages[0].Role != "user" {
		return empty, fmt.Errorf("expected one Qwen Image user message on the synchronous channel")
	}
	a.IsSyncImageModel = true
	images, texts := 0, 0
	for _, part := range req.Input.Messages[0].Content {
		if part.Image != "" {
			images++
		}
		if strings.TrimSpace(part.Text) != "" {
			texts++
		}
	}
	v := req.Parameters
	if v.Seed != nil && (*v.Seed < 0 || *v.Seed > 2147483647) {
		return empty, fmt.Errorf("invalid Qwen seed")
	}
	if v.ResponseFormat != "" && v.ResponseFormat != "url" && v.ResponseFormat != "b64_json" {
		return empty, fmt.Errorf("invalid Qwen response_format")
	}
	if v.PromptExtendMode != "" && v.PromptExtendMode != "agent" && v.PromptExtendMode != "direct" {
		return empty, fmt.Errorf("invalid prompt_extend_mode")
	}
	if texts != 1 || images > 10 || req.Model != "qwen-image-3.5" && images > 3 || v.N < 1 || v.N > 6 || v.ResponseFormat == "b64_json" && v.N != 1 {
		return empty, fmt.Errorf("invalid Qwen image input, n or response_format")
	}
	edit := v.ConsistentEdit != nil && *v.ConsistentEdit
	rgba := v.ForceRGBA != nil && *v.ForceRGBA
	if edit && (images == 0 || rgba) || req.Model != "qwen-image-3.5" && (v.ConsistentEdit != nil || v.ForceRGBA != nil) || req.Model == "qwen-image-3.5" && v.NegativePrompt != "" {
		return empty, fmt.Errorf("unsupported Qwen editing options")
	}
	if v.Size == "" || v.Size == "auto" {
		return relaycommon.ImageReservation(p, images, v.N, false, "1K", "2K")
	}
	w, h, err := relaycommon.ImageDimensions(v.Size)
	if err != nil || w*h < 512*512 || w*h > 2048*2048 || w > 8*h || h > 8*w {
		return empty, fmt.Errorf("invalid Qwen image size")
	}
	return relaycommon.ImageReservation(p, images, v.N, false, qwenImageTier(w*h))
}

func qwenImageUsage(usage AliUsage, reserved relaycommon.MediaUsage, outputs []dto.ImageData) (*relaycommon.MediaUsage, error) {
	if usage.InputImageCount != nil && (reserved.Inputs == nil || *usage.InputImageCount != *reserved.Inputs) {
		return nil, fmt.Errorf("inconsistent Qwen input count")
	}
	if usage.OutputImageCount == nil || *usage.OutputImageCount != len(outputs) || len(outputs) == 0 || len(outputs) > len(reserved.Images) {
		return nil, fmt.Errorf("inconsistent Qwen image counts")
	}
	tier := map[string]string{"qima_output_1k": "1K", "qima_output_2k": "2K"}[usage.OutputImageType]
	if usage.OutputWidth != nil || usage.OutputHeight != nil {
		if usage.OutputWidth == nil || usage.OutputHeight == nil || *usage.OutputWidth <= 0 || *usage.OutputHeight <= 0 || *usage.OutputWidth > 65535 || *usage.OutputHeight > 65535 {
			return nil, fmt.Errorf("invalid Qwen output dimensions")
		}
		area := *usage.OutputWidth * *usage.OutputHeight
		if area < 512*512 || area > 2048*2048 || usage.OutputImageType != "" && qwenImageTier(area) != tier {
			return nil, fmt.Errorf("conflicting Qwen output tier")
		}
		tier = qwenImageTier(area)
	}
	if usage.OutputImageType != "" && tier == "" || usage.InputImageType != "" && usage.InputImageType != "qima_input_"+strings.ToLower(tier) {
		return nil, fmt.Errorf("unknown or inconsistent Qwen image type")
	}
	actual := &relaycommon.MediaUsage{Inputs: usage.InputImageCount, Images: make([]string, len(outputs))}
	for i := range outputs {
		actual.Images[i] = tier
	}
	return actual, nil
}

func applyQwenOptions(req dto.ImageRequest, v *AliImageParameters) error {
	for key, dest := range map[string]any{"consistent_edit": &v.ConsistentEdit, "force_rgba": &v.ForceRGBA, "enable_thinking": &v.EnableThinking, "prompt_extend_mode": &v.PromptExtendMode, "prompt_extend": &v.PromptExtend, "seed": &v.Seed, "negative_prompt": &v.NegativePrompt} {
		if raw, ok := req.Extra[key]; ok {
			if err := common.Unmarshal(raw, dest); err != nil {
				return fmt.Errorf("invalid %s", key)
			}
		}
	}
	return nil
}

func qwenOutputs(output AliOutput) []dto.ImageData {
	var images []dto.ImageData
	seen := map[string]bool{}
	for _, choice := range output.Choices {
		if choice.FinishReason != "" && choice.FinishReason != "stop" {
			continue
		}
		for _, part := range choice.Message.Content {
			if part.Image == "" || seen[part.Image] {
				continue
			}
			seen[part.Image] = true
			data := dto.ImageData{}
			if strings.HasPrefix(part.Image, "http") {
				data.Url = part.Image
			} else {
				data.B64Json = part.Image
			}
			images = append(images, data)
		}
	}
	return images
}
