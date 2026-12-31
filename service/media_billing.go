package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

// Once dispatch may have succeeded, retain the reservation for reconciliation.
// A failed settlement or missing evidence must never trigger a second generation.
func SettleMediaImage(c *gin.Context, info *relaycommon.RelayInfo) error {
	s := info.MediaBilling
	if s.Status == "settled" {
		return nil
	}
	if s.Actual == nil || s.Actual.Layer != s.Reserved.Layer || len(s.Actual.Images) > len(s.Reserved.Images) {
		return fmt.Errorf("missing or inconsistent image usage")
	}
	quota, clamp, err := s.Quota(*s.Actual)
	info.QuotaClamp = clamp
	if err != nil {
		return err
	}
	if err := SettleBilling(c, info, quota); err != nil {
		return err
	}
	s.Status = "settled"
	info.PriceData.Quota = quota
	LogTaskConsumption(c, info)
	return nil
}

func settleMediaTask(ctx context.Context, ch *model.Channel, task *model.Task, result *relaycommon.TaskInfo) {
	s := task.PrivateData.BillingContext.MediaBilling
	if s.Status == "settled" {
		return
	}
	s.Status = "review"
	defer persistTaskPrivateData(ctx, task)
	if result == nil || result.VideoUsage == nil {
		logger.LogError(ctx, "missing media usage, reservation retained: "+task.TaskID)
		return
	}
	v := result.VideoUsage
	preview := task.Properties.UpstreamModelName == constant.Kling45Preview || task.Properties.UpstreamModelName == constant.DashScopeKling45Preview
	if ch != nil && ch.Type == constant.ChannelTypeKling {
		missingInput := s.Reserved.Reference != nil && *s.Reserved.Reference && !v.HasInputDuration
		if v.BillableOutputSeconds == 0 || !v.HasOutputDuration || missingInput {
			logger.LogError(ctx, "missing Kling billing evidence: "+task.TaskID)
			return
		}
		// Official task queries need not echo settings. Verify resolution from
		// the delivered file. Dynamic range is controlled by the submitted settings.
		if preview && v.Resolution == "" && v.Draft != nil {
			v.Resolution = "480P"
		}
		if v.Resolution == "" {
			if probe, err := probeDeliveredTaskVideo(ctx, ch, task, result); err == nil {
				v.Resolution, _ = b.ResolutionFromDimensions(probe.Width, probe.Height)
			}
		}
		if !preview && (v.BillableOutputSeconds > 30 || v.Resolution == "480P") {
			logger.LogError(ctx, "unexpected Kling 4.0 output: "+task.TaskID)
			return
		}
		if v.HDR == nil {
			v.HDR = s.Reserved.HDR
		}
	}
	if v.Unverified || s.Reserved.Resolution != "" && v.Resolution == "" || v.Resolution == "4K" && s.Reserved.HDR != nil && v.HDR == nil {
		logger.LogError(ctx, "unverified video specifications: "+task.TaskID)
		return
	}
	if s.Pricing.Mode == b.MediaTokens && (v.Resolution == "" || result.TotalTokens != 0 && result.TotalTokens != result.CompletionTokens) {
		logger.LogError(ctx, "unverified video token usage: "+task.TaskID)
		return
	}
	u := relaycommon.MediaUsage{Resolution: v.Resolution, Reference: s.Reserved.Reference, HDR: v.HDR, Audio: v.Audio, ServedModel: v.ServedModel, BilledSeconds: v.BilledSeconds, Tokens: result.CompletionTokens}
	if v.DerivedOutput && s.Pricing.Mode != b.MediaBilled && u.Reference != nil && *u.Reference && !v.HasInputDuration {
		logger.LogError(ctx, "cannot derive output duration without input duration: "+task.TaskID)
		return
	}
	if u.Audio == nil {
		u.Audio = s.Reserved.Audio
	}
	if v.HasOutputDuration && !(s.Pricing.Mode == b.MediaBilled && v.DerivedOutput) {
		u.OutputSeconds = v.OutputVideoSeconds
	}
	if v.BillableOutputSeconds > 0 {
		u.FileSeconds = u.OutputSeconds
		u.OutputSeconds = v.BillableOutputSeconds
	}
	if v.HasInputDuration {
		u.InputSeconds = &v.InputVideoSeconds
	}
	if u.Reference != nil && !*u.Reference {
		if v.InputVideoSeconds != 0 {
			logger.LogError(ctx, "unexpected video input: "+task.TaskID)
			return
		}
		u.InputSeconds = common.GetPointer(0.0)
	}
	if u.Reference != nil && *u.Reference && s.Pricing.Mode == b.MediaIO && (!v.HasInputDuration || v.InputVideoSeconds <= 0) {
		logger.LogError(ctx, "missing physical input duration: "+task.TaskID)
		return
	}
	if s.Pricing.Mode == b.MediaBilled && u.Reference != nil && *u.Reference && u.InputSeconds != nil && *u.InputSeconds <= 0 {
		logger.LogError(ctx, "conflicting reference video usage: "+task.TaskID)
		return
	}
	if u.BilledSeconds > 0 && u.OutputSeconds > 0 && u.InputSeconds != nil {
		physical := *u.InputSeconds + u.OutputSeconds
		if s.Pricing.Mode == b.MediaBilled && *u.InputSeconds > 0 {
			physical = max(*u.InputSeconds, u.OutputSeconds) + u.OutputSeconds
		}
		if math.Abs(physical-u.BilledSeconds) > 0.000001 {
			logger.LogError(ctx, "conflicting video durations: "+task.TaskID)
			return
		}
	}
	if preview && (u.Resolution != s.Reserved.Resolution || !(u.OutputSeconds >= 3 && u.OutputSeconds <= constant.Kling45MaxSeconds) ||
		u.Audio != nil && !*u.Audio || u.HDR != nil && *u.HDR || v.Draft != nil && u.Resolution != "480P") {
		logger.LogError(ctx, "conflicting Kling 4.5 usage: "+task.TaskID)
		return
	}
	if s.Pricing.Mode != b.MediaBilled {
		u.BilledSeconds = 0
	}
	s.Actual = &u
	quota, clamp, err := s.Quota(u)
	if err == nil {
		err = recalculateTaskQuota(ctx, task, quota, "media "+s.Pricing.Mode, clamp)
	}
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("media settlement requires review task=%s: %v", task.TaskID, err))
		return
	}
	if preview && u.Resolution == "480P" && v.Draft != nil {
		if v.Draft.ExpiresAt == 0 {
			v.Draft.ExpiresAt = time.Unix(task.FinishTime, 0).Add(14 * 24 * time.Hour).UnixMilli()
		}
		task.PrivateData.Draft = v.Draft
	}
	s.Status = "settled"
}

func DefiniteMediaRejection(status int) bool {
	return status >= 400 && status < 500 && status != 408 && status != 409
}

func RecordUncertainMediaImage(c *gin.Context, info *relaycommon.RelayInfo) {
	info.MediaBilling.Status = "review"
	logger.LogWarn(c, fmt.Sprintf("media image requires review request=%s reserved=%d", c.GetString(common.RequestIdKey), info.FinalPreConsumedQuota))
	LogTaskConsumption(c, info)
}
