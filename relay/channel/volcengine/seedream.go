package volcengine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func (a *Adaptor) MediaReservation(_ *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	return SeedreamReservation(info.UpstreamModelName, p, body)
}

func SeedreamReservation(model string, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	var req struct {
		Model        string
		Image        json.RawMessage
		N            *int
		Stream       *bool
		Size         string
		Layer        *bool `json:"layer_decomposition"`
		LayerOptions *struct {
			Max *int `json:"max_images"`
		} `json:"layer_decomposition_options"`
		Sequence        string `json:"sequential_image_generation"`
		SequenceOptions *struct {
			Max *int `json:"max_images"`
		} `json:"sequential_image_generation_options"`
	}
	var empty relaycommon.MediaUsage
	if err := common.Unmarshal(body, &req); err != nil {
		return empty, err
	}
	name := strings.TrimPrefix(model, "doubao-")
	v4 := strings.HasPrefix(name, "seedream-4-0")
	v55 := strings.HasPrefix(name, "seedream-5-5")
	v5 := strings.HasPrefix(name, "seedream-5-0-pro") || strings.HasPrefix(name, "seedream-5-0-flash")
	if p.Mode != b.MediaImage || req.Model != model || !v4 && !v55 && !v5 || req.Stream != nil && *req.Stream || req.N != nil && *req.N != 1 {
		return empty, fmt.Errorf("unsupported Seedream model, stream or n")
	}
	if v4 && p.Input != nil {
		return empty, fmt.Errorf("Seedream 4.0 does not report input_images")
	}
	images, err := relaycommon.ImageReferences(req.Image)
	if err != nil || len(images) > 14 || !v4 && len(images) > 10 {
		return empty, fmt.Errorf("invalid Seedream reference images")
	}
	layer := req.Layer != nil && *req.Layer
	count := 1
	if req.Sequence != "" && req.Sequence != "disabled" && req.Sequence != "auto" {
		return empty, fmt.Errorf("invalid sequential_image_generation")
	}
	if req.Sequence == "auto" {
		if !v4 {
			return empty, fmt.Errorf("group generation requires Seedream 4.0")
		}
		count = 15
		if o := req.SequenceOptions; o != nil && o.Max != nil {
			count = *o.Max
		}
		if count < 1 || count > 15 {
			return empty, fmt.Errorf("invalid sequential max_images")
		}
		count = min(count, 15-len(images))
	} else if req.SequenceOptions != nil {
		return empty, fmt.Errorf("unexpected group options")
	}
	if layer {
		if v4 || len(images) != 1 {
			return empty, fmt.Errorf("layer decomposition requires a single input on Seedream 5")
		}
		count = 17
		if v55 {
			count = 30
		}
		if o := req.LayerOptions; o != nil {
			if !v55 {
				return empty, fmt.Errorf("layer options require Seedream 5.5")
			}
			if o.Max != nil {
				count = *o.Max
			}
			if count < 2 || count > 100 {
				return empty, fmt.Errorf("invalid layer max_images")
			}
		}
	} else if req.LayerOptions != nil {
		return empty, fmt.Errorf("unexpected layer options")
	}
	size := req.Size
	if size == "" {
		size = "2K"
		if layer {
			size = "auto"
		}
	}
	if layer {
		if size != "auto" && size != "1K" && size != "1.5K" && size != "2K" {
			return empty, fmt.Errorf("invalid layer size")
		}
		tiers := []string{"1.5K"}
		if size == "auto" || size == "2K" {
			tiers = append(tiers, "2K")
		}
		return relaycommon.ImageReservation(p, len(images), count, true, tiers...)
	}
	switch size {
	case "1K":
		if !v4 {
			size = "1.5K"
		}
	case "1.5K":
		if v4 {
			return empty, fmt.Errorf("unsupported Seedream 4.0 size")
		}
	case "2K":
	case "4K":
		if !v4 {
			return empty, fmt.Errorf("use explicit dimensions for UHD")
		}
	default:
		w, h, err := relaycommon.ImageDimensions(size)
		maxArea := 4624220
		if v55 {
			maxArea = 8294400
		}
		if v4 {
			maxArea = 16777216
		}
		if err != nil || w*h < 921600 || w*h > maxArea || w > 16*h || h > 16*w {
			return empty, fmt.Errorf("invalid Seedream size")
		}
		size = seedreamTier(model, w*h)
	}
	// 4.0 has no documented pixel billing tiers, only a successful count.
	if v4 {
		size = ""
	}
	return relaycommon.ImageReservation(p, len(images), count, false, size)
}

// Billing tiers follow area, including the shared lower tier for 1K and 1.5K.
func seedreamTier(model string, area int) string {
	if strings.Contains(model, "seedream-4-0") {
		return ""
	}
	if area <= 2610000 {
		return "1.5K"
	}
	if area <= 4630000 {
		return "2K"
	}
	return "4K"
}

func SeedreamUsage(model string, reserved relaycommon.MediaUsage, body []byte) (*relaycommon.MediaUsage, error) {
	var resp struct {
		Model string
		Usage struct {
			Input     *int `json:"input_images"`
			Generated *int `json:"generated_images"`
		}
		Data []struct {
			URL, Size string
			Base64    string `json:"b64_json"`
			Error     any
			Preview   bool
		}
	}
	if err := common.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	if resp.Usage.Input != nil && (reserved.Inputs == nil || *resp.Usage.Input != *reserved.Inputs) {
		return nil, fmt.Errorf("conflicting Seedream input count")
	}
	actual := &relaycommon.MediaUsage{Inputs: resp.Usage.Input, Layer: reserved.Layer, ServedModel: resp.Model}
	seen := map[string]bool{}
	for _, item := range resp.Data {
		if item.Error != nil || item.Preview || item.URL == "" && item.Base64 == "" || seen[item.URL] || seen[item.Base64] {
			continue
		}
		if item.URL != "" {
			seen[item.URL] = true
		}
		if item.Base64 != "" {
			seen[item.Base64] = true
		}
		tier := ""
		if item.Size != "" {
			w, h, err := relaycommon.ImageDimensions(item.Size)
			if err != nil || w*h > 16777216 || !strings.Contains(model, "seedream-4-0") && w*h > 8300000 {
				return nil, fmt.Errorf("invalid Seedream result size")
			}
			tier = seedreamTier(model, w*h)
		}
		actual.Images = append(actual.Images, tier)
	}
	if resp.Usage.Generated == nil || *resp.Usage.Generated != len(actual.Images) || len(actual.Images) < 1 || len(actual.Images) > len(reserved.Images) {
		return nil, fmt.Errorf("inconsistent Seedream output count")
	}
	return actual, nil
}

func seedreamResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err == nil {
		info.MediaBilling.Actual, err = SeedreamUsage(info.UpstreamModelName, info.MediaBilling.Reserved, body)
	}
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, 502)
	}
	service.IOCopyBytesGracefully(c, resp, body)
	return &dto.Usage{}, nil
}
