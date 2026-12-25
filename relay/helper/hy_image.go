package helper

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// Check the original keys before ImageRequest normalization drops unknown fields and defaults n=0.
func parseHyImageRequest(c *gin.Context, mode int) (*dto.ImageRequest, error) {
	if mode != relayconstant.RelayModeImagesGenerations {
		return nil, errors.New("hy-image-v3.5 requires /v1/images/generations")
	}
	fields := map[string]any{}
	switch c.ContentType() {
	case gin.MIMEJSON:
		if err := common.UnmarshalBodyReusable(c, &fields); err != nil {
			return nil, err
		}
	case gin.MIMEMultipartPOSTForm, gin.MIMEPOSTForm:
		var values url.Values
		if c.ContentType() == gin.MIMEMultipartPOSTForm {
			form, err := common.ParseMultipartFormReusable(c)
			if err != nil {
				return nil, err
			}
			defer form.RemoveAll()
			if len(form.File) > 0 {
				return nil, errors.New("reference images are not supported")
			}
			values = form.Value
		} else {
			storage, err := common.GetBodyStorage(c)
			if err != nil {
				return nil, err
			}
			data, err := storage.Bytes()
			if err != nil {
				return nil, err
			}
			values, err = url.ParseQuery(string(data))
			if err != nil {
				return nil, err
			}
		}
		for k, v := range values {
			if len(v) != 1 {
				return nil, fmt.Errorf("duplicate parameter %q", k)
			}
			fields[k] = v[0]
		}
		if values.Get("n") == "1" {
			fields["n"] = 1
		}
		if values.Get("stream") == "false" {
			fields["stream"] = false
		}
	default:
		return nil, errors.New("unsupported image content type")
	}
	for key, val := range fields {
		switch key {
		case "model", "prompt", "size", "quality", "n", "stream", "response_format":
			if val == nil {
				return nil, fmt.Errorf("%s must not be null", key)
			}
		default:
			return nil, fmt.Errorf("unsupported image parameter %q", key)
		}
	}
	// Decode the original JSON so large or fractional counts cannot round to 1.
	req := &dto.ImageRequest{}
	if c.ContentType() == gin.MIMEJSON {
		if err := common.UnmarshalBodyReusable(c, req); err != nil {
			return nil, err
		}
	} else {
		data, err := common.Marshal(fields)
		if err != nil {
			return nil, err
		}
		if err = common.Unmarshal(data, req); err != nil {
			return nil, err
		}
	}
	if req.Model != common.HyImageModel {
		return nil, errors.New("invalid image model")
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	if req.N != nil && (*req.N > dto.MaxImageN || *req.N != 1) {
		return nil, errors.New("n must be 1")
	}
	if req.Stream != nil && *req.Stream {
		return nil, errors.New("stream is not supported")
	}
	if req.Quality != "" && req.Quality != "auto" {
		return nil, errors.New("quality must be auto")
	}
	if req.ResponseFormat != "" && req.ResponseFormat != "b64_json" {
		return nil, errors.New("response_format must be b64_json")
	}
	if req.Size != "" && req.Size != "auto" {
		x, y, _ := strings.Cut(req.Size, "x")
		w, e1 := strconv.ParseUint(x, 10, 16)
		h, e2 := strconv.ParseUint(y, 10, 16)
		if e1 != nil || e2 != nil || w < 256 || h < 256 || w > 8192 || h > 8192 || w*h > 4194304 {
			return nil, errors.New("invalid size: expected WIDTHxHEIGHT, sides 256..8192 and at most 4194304 pixels")
		}
	}
	return req, nil
}

func hyImagePrice(info *relaycommon.RelayInfo, group types.GroupRatioInfo) (types.PriceData, error) {
	p := types.PriceData{GroupRatioInfo: group, ModelPrice: -1, CompletionRatio: 1}
	if billing_setting.GetBillingMode(info.OriginModelName) != billing_setting.BillingModeRatio {
		return p, errors.New("hy-image-v3.5 requires a single token rate")
	}
	_, perCall, err := resolveModelPrice(info, false)
	if err != nil {
		return p, err
	}
	if perCall {
		return p, errors.New("hy-image-v3.5 cannot be priced per request")
	}
	if info.CNYQuote != nil {
		p.ModelRatio = info.CNYQuote.ModelRatio()
	} else {
		var ok bool
		p.ModelRatio, ok = ratio_setting.GetModelRatioCopy()[common.HyImageModel]
		if !ok {
			return p, errors.New("configure a token rate for hy-image-v3.5")
		}
	}
	info.PriceData = p
	p.QuotaToPreConsume, err = info.HyImageQuota(common.HyImageMaxTokens)
	if err != nil {
		return p, err
	}
	p.FreeModel = p.QuotaToPreConsume == 0
	info.PriceData = p
	info.ForcePreConsume = true
	return p, nil
}
