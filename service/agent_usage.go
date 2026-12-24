package service

import (
	"context"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type AgentUsage struct {
	TraceID            string   `json:"traceId"`
	BillingScope       string   `json:"billingScope"`
	Models             []string `json:"models"`
	RequestCount       int      `json:"requestCount"`
	FailedRequestCount int      `json:"failedRequestCount"`
	UncachedInput      int64    `json:"uncachedInputTokens"`
	CacheRead          int64    `json:"cacheReadTokens"`
	CacheWrite         int64    `json:"cacheWriteTokens"`
	Input              int64    `json:"inputTokens"`
	Output             int64    `json:"outputTokens"`
	Total              int64    `json:"totalTokens"`
	CreditsUsed        float64  `json:"creditsUsed"`
	MediaPending       bool     `json:"mediaPending"`
}

func AgentTraceUsage(ctx context.Context, userID int, traceID string, since int64, mediaIDs []string) (AgentUsage, error) {
	usage := AgentUsage{TraceID: traceID, BillingScope: "personal", Models: []string{}}
	requests, err := model.AgentTraceRequests(ctx, userID, traceID, since)
	if err != nil {
		return usage, err
	}
	tasks, err := model.AgentMediaTasks(ctx, userID, mediaIDs, since)
	if err != nil {
		return usage, err
	}
	for _, task := range tasks {
		status := "success"
		switch task.Status {
		case model.TaskStatusSuccess:
		case model.TaskStatusFailure:
			status = "failed"
		default:
			usage.MediaPending = true
			status = "pending"
		}
		if task.Properties.RequestID != "" {
			requests = append(requests, model.AgentRequest{RequestID: task.Properties.RequestID, ModelName: task.Properties.OriginModelName, Status: status})
		}
	}
	ids := make([]string, 0, len(requests))
	seen := make(map[string]bool)
	for _, r := range requests {
		if seen[r.RequestID] {
			continue
		}
		seen[r.RequestID] = true
		ids = append(ids, r.RequestID)
		if r.Status == "failed" {
			usage.FailedRequestCount++
		}
		if r.ModelName != "" && !slices.Contains(usage.Models, r.ModelName) {
			usage.Models = append(usage.Models, r.ModelName)
		}
	}
	usage.RequestCount = len(ids)
	logs, err := model.AgentEffectiveLogs(ctx, userID, ids)
	if err != nil {
		return usage, err
	}
	quota := decimal.Zero
	for _, log := range logs {
		if log.Type == model.LogTypeRefund {
			quota = quota.Sub(decimal.NewFromInt(int64(log.Quota)))
			continue
		}
		quota = quota.Add(decimal.NewFromInt(int64(log.Quota)))
		if !seen[log.RequestId] {
			continue
		}
		delete(seen, log.RequestId)
		var meta usageAuditMetadata
		if log.Other != "" {
			if err := common.UnmarshalJsonStr(log.Other, &meta); err != nil {
				return usage, err
			}
		}
		if meta.CacheRead == nil {
			meta.CacheRead = new(int64)
		}
		if meta.Semantic == "" && !meta.Claude && !strings.HasPrefix(meta.Admin.BillingPath, "billing-usage-anthropic") && meta.Write5m == 0 && meta.Write1h == 0 {
			meta.Semantic = "openai"
		}
		tokens, _, issue := normalizedUsageTokens(log, meta)
		if issue != "" {
			return usage, model.ErrBillingEvidenceIntegrity
		}
		usage.UncachedInput += tokens.Input
		usage.CacheRead += tokens.CacheRead
		usage.CacheWrite += tokens.CacheWrite
		usage.Output += tokens.Output
	}
	usage.Input = usage.UncachedInput + usage.CacheRead + usage.CacheWrite
	usage.Total = usage.Input + usage.Output
	usage.CreditsUsed = agentDisplayAmount(quota)
	return usage, nil
}
