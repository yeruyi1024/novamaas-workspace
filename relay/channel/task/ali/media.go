package ali

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/wan3common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func (a *TaskAdaptor) MediaReservation(c *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	return a.wanReservation(c, info, p, body, a)
}

func (a *NativeAdaptor) MediaReservation(c *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte) (relaycommon.MediaUsage, error) {
	return a.wanReservation(c, info, p, body, a)
}

func (a *TaskAdaptor) wanReservation(c *gin.Context, info *relaycommon.RelayInfo, p b.MediaPricing, body []byte, estimator channel.VideoPerSecondBillingAdaptor) (relaycommon.MediaUsage, error) {
	var empty relaycommon.MediaUsage
	if a.kling != nil {
		var sent klingRequest
		if err := common.Unmarshal(body, &sent); err != nil {
			return empty, err
		}
		if sent.Model != info.UpstreamModelName || sent.Input.DraftID != a.kling.Input.DraftID {
			return empty, fmt.Errorf("inconsistent outbound Kling model")
		}
		return sent.reservation(a.draftSeconds)
	}
	var sent wan3VideoRequest
	if err := common.Unmarshal(body, &sent); err != nil {
		return empty, err
	}
	if a.wan3Parsed == nil || a.wan3Request == nil || sent.Parameters == nil || sent.Model != a.wan3Request.Model || (!wan3common.IsWan30Model(sent.Model) && !wan3common.IsHappyWanModel(sent.Model)) {
		return empty, fmt.Errorf("unsupported DashScope video protocol")
	}
	if p.Mode != b.MediaIO && p.Mode != b.MediaOutput {
		return empty, fmt.Errorf("Wan requires physical seconds")
	}
	if info.ChannelType != constant.ChannelTypeAli && info.ChannelType != constant.ChannelTypeBGWHCM {
		return empty, fmt.Errorf("unsupported video channel")
	}
	est, taskErr := estimator.EstimateVideoPerSecondBilling(c, info, nil)
	if taskErr != nil {
		return empty, fmt.Errorf("invalid video reservation: %s", taskErr.Message)
	}
	params := sent.Parameters
	res := strings.TrimSuffix(est.SentResolution, " HDR")
	if res != params.Resolution || params.Duration == nil || *params.Duration != a.wan3Parsed.EffectiveDuration() || params.DynamicRange != a.wan3Parsed.DynamicRange {
		return empty, fmt.Errorf("inconsistent outbound Wan parameters")
	}
	u := relaycommon.MediaUsage{Resolution: res, Reference: &est.HasInputVideo, OutputSeconds: est.PreConsumeOutputSeconds, InputSeconds: &est.PreConsumeInputSeconds, HDR: common.GetPointer(params.DynamicRange == "hdr")}
	if params.Audio != nil {
		u.Audio = common.GetPointer(bool(*params.Audio))
	}
	return u, nil
}
