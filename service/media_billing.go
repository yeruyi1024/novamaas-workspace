package service

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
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

func settleMediaTask(ctx context.Context, task *model.Task, result *relaycommon.TaskInfo) {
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
	u := relaycommon.MediaUsage{Resolution: v.Resolution, Reference: s.Reserved.Reference, HDR: v.HDR, Audio: v.Audio, ServedModel: v.ServedModel, BilledSeconds: v.BilledSeconds, Tokens: result.CompletionTokens}
	if v.HasOutputDuration {
		u.OutputSeconds = v.OutputVideoSeconds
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
	s.Actual = &u
	quota, clamp, err := s.Quota(u)
	if err == nil {
		err = recalculateTaskQuota(ctx, task, quota, "media "+s.Pricing.Mode, clamp)
	}
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("media settlement requires review task=%s: %v", task.TaskID, err))
		return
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
