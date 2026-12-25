package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Keep the image private until both the provider result and the settlement
// have been checked. This path never falls through to the generic usage defaults.
func relayHyImage(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request dto.ImageRequest) *types.NewAPIError {
	converted, err := adaptor.ConvertImageRequest(c, info, request)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
	}
	body, err := common.Marshal(converted)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	// Bound synchronous requests even when RELAY_TIMEOUT is unset, and
	// preserve the earlier Agent worker deadline through image download.
	parent := c.Request
	ctx, cancel := context.WithTimeout(parent.Context(), 15*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeDoRequestFailed, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
	}
	c.Request = parent.WithContext(ctx)
	defer func() { c.Request = parent }()
	order, apiErr := service.ReserveHyImage(c, info)
	if apiErr != nil {
		return apiErr
	}
	// Suppress retries by clients that honor the OpenAI retry hint.
	c.Header("x-should-retry", "false")
	review := types.NewErrorWithStatusCode(errors.New("image request requires reconciliation; do not resubmit"), types.ErrorCodeBadResponse, 502, types.ErrOptionWithSkipRetry())
	raw, err := adaptor.DoRequest(c, info, bytes.NewReader(body))
	if err != nil {
		if err = order.Advance("transport_failed"); err != nil {
			logger.LogError(c, "cannot save image transport failure")
		}
		return review
	}
	result, apiErr := adaptor.DoResponse(c, raw.(*http.Response), info)
	output := result.(*tencent.ImageResult)
	order.UpstreamRequestID = c.GetString(common.UpstreamRequestIdKey)
	order.Tokens = info.HyImageTokens
	if apiErr != nil {
		if err = order.Advance(output.Failure); err != nil {
			return review
		}
		if output.Failure == "rejected" && order.Release(0) == nil {
			return types.NewErrorWithStatusCode(errors.New("Tencent rejected the image request"), types.ErrorCodeBadResponse, 400, types.ErrOptionWithSkipRetry())
		}
		return review
	}
	if err = service.SettleHyImage(c, info, order, output.Usage); err != nil {
		logger.LogError(c, "image accounting failed at "+order.Stage)
		return review
	}
	data, err := common.Marshal(gin.H{"created": time.Now().Unix(), "data": []gin.H{{"b64_json": base64.StdEncoding.EncodeToString(output.Image)}}})
	if err != nil {
		return review
	}
	c.Header("Content-Type", "application/json")
	n, err := c.Writer.Write(data)
	status := "delivered"
	if err != nil || n != len(data) {
		status = "write_failed"
	} else if c.GetString("agent_session_id") == "background" {
		status = "worker"
	}
	if err = order.SetDelivery(status); err != nil {
		logger.LogError(c, "cannot record image delivery")
	}
	if status == "write_failed" {
		return review
	}
	return nil
}
