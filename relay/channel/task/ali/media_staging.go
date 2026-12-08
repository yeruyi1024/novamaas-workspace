package ali

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	storageService "github.com/QuantumNous/new-api/service/storage"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type aliStagedRequest struct {
	original []byte
	outbound []byte
	count    int
}

type aliStagingError struct {
	statusCode int
	code       string
	err        error
}

func (e *aliStagingError) Error() string {
	if e == nil || e.err == nil {
		return "base64 staging failed"
	}
	return e.err.Error()
}

func (e *aliStagingError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (e *aliStagingError) HTTPStatusCode() int {
	if e == nil || e.statusCode == 0 {
		return http.StatusInternalServerError
	}
	return e.statusCode
}

func (e *aliStagingError) ErrorCode() string {
	if e == nil || e.code == "" {
		return "base64_staging_failed"
	}
	return e.code
}

func (e *aliStagingError) ShouldSkipRetry() bool { return true }

func wrapAliStagingError(err error) error {
	if err == nil {
		return nil
	}
	var existing *aliStagingError
	if errors.As(err, &existing) {
		return err
	}
	statusCode := http.StatusInternalServerError
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) {
		statusCode = statusErr.HTTPStatusCode()
	}
	code := "base64_staging_failed"
	if statusCode == http.StatusServiceUnavailable {
		code = "base64_staging_unavailable"
	}
	return &aliStagingError{
		statusCode: statusCode,
		code:       code,
		err:        err,
	}
}

func stageAliMedia(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, []byte, error) {
	upstreamModel := gjson.GetBytes(body, "model").String()
	if !isAliWan3ProtocolModel(upstreamModel) {
		return body, body, nil
	}
	const cacheKey = "ali_base64_staging"
	original := append([]byte(nil), body...)
	cached, _ := c.Get(cacheKey)
	staged, _ := cached.(aliStagedRequest)
	if staged.count > 0 && bytes.Equal(staged.original, original) {
		body = append([]byte(nil), staged.outbound...)
	} else {
		stagingInfo := info
		if stagingInfo == nil {
			stagingInfo = &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
		} else if stagingInfo.TaskRelayInfo == nil {
			copied := *stagingInfo
			copied.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
			stagingInfo = &copied
		}
		var err error
		body, staged.count, err = taskcommon.MaterializeVideoTaskBase64(c, body, stagingInfo, model.StoragePolicyRelayMediaTemp, storageService.Base64StagingSourceAli)
		if err != nil {
			common.SetContextKey(c, constant.ContextKeyTemporaryMediaConvertedCount, 0)
			common.SetContextKey(c, constant.ContextKeyTemporaryMediaConverted, false)
			return nil, nil, wrapAliStagingError(err)
		}
		if staged.count > 0 {
			c.Set(cacheKey, aliStagedRequest{
				original: original,
				outbound: append([]byte(nil), body...),
				count:    staged.count,
			})
		}
	}

	isHappyWan := strings.HasPrefix(strings.ToLower(strings.TrimSpace(upstreamModel)), "happywan")
	if err := validateOutboundAliMedia(original, body, isHappyWan); err != nil {
		return nil, nil, err
	}

	common.SetContextKey(c, constant.ContextKeyTemporaryMediaConvertedCount, staged.count)
	common.SetContextKey(c, constant.ContextKeyTemporaryMediaConverted, staged.count > 0)

	snapshot := append([]byte(nil), body...)
	for i, item := range gjson.GetBytes(body, "input.media").Array() {
		rawURL := item.Get("url").String()
		masked := relaycommon.SanitizeURLForLog(rawURL)
		if masked != rawURL {
			var err error
			snapshot, err = sjson.SetBytes(snapshot, fmt.Sprintf("input.media.%d.url", i), masked)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	return body, snapshot, nil
}

func validateOutboundAliMedia(original, outbound []byte, isHappyWan bool) error {
	origItems := gjson.GetBytes(original, "input.media").Array()
	outItems := gjson.GetBytes(outbound, "input.media").Array()
	for i, item := range outItems {
		mediaType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
		mustStage := wan3common.IsVideoMediaType(mediaType) || (!isHappyWan && storageService.IsAliAudioMediaType(mediaType))
		if !mustStage {
			continue
		}
		outURL := strings.TrimSpace(item.Get("url").String())
		if strings.HasPrefix(strings.ToLower(outURL), "data:") {
			return &aliStagingError{
				statusCode: http.StatusBadGateway,
				code:       "invalid_outbound_media",
				err:        fmt.Errorf("outbound input.media[%d] (%s) must not remain an inline data URI", i, mediaType),
			}
		}
		if i < len(origItems) && strings.HasPrefix(strings.ToLower(strings.TrimSpace(origItems[i].Get("url").String())), "data:") {
			if err := storageService.ValidateSignedHTTPSURL(outURL); err != nil {
				return &aliStagingError{
					statusCode: http.StatusBadGateway,
					code:       "invalid_outbound_media",
					err:        fmt.Errorf("outbound input.media[%d]: %w", i, err),
				}
			}
		}
	}
	return nil
}

func isOSSResourceURI(rawURL string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(rawURL)), "oss://")
}

func hasAliOSSResource(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input.media").Array() {
		if isOSSResourceURI(item.Get("url").String()) {
			return true
		}
	}
	for _, field := range []string{"input.img_url", "input.first_frame_url", "input.last_frame_url", "input.audio_url"} {
		if isOSSResourceURI(gjson.GetBytes(body, field).String()) {
			return true
		}
	}
	return false
}

func hasAliWan3OSSResource(req *wan3VideoRequest) bool {
	if req == nil {
		return false
	}
	for _, item := range req.Input.Media {
		if isOSSResourceURI(item.URL) {
			return true
		}
	}
	return isOSSResourceURI(req.Input.ImgURL) ||
		isOSSResourceURI(req.Input.FirstFrameURL) ||
		isOSSResourceURI(req.Input.LastFrameURL) ||
		isOSSResourceURI(req.Input.AudioURL)
}
