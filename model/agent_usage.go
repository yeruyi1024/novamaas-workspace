package model

import (
	"context"

	"github.com/samber/lo"
	"gorm.io/gorm/clause"
)

type AgentSession struct {
	ID        int64  `gorm:"primaryKey"`
	UserID    int    `gorm:"uniqueIndex:agent_session_owner"`
	SessionID string `gorm:"size:180;uniqueIndex:agent_session_owner"`
	Title     string `gorm:"type:text"`
	Revision  int64
	CreatedAt int64 `gorm:"autoCreateTime:milli"`
	UpdatedAt int64 `gorm:"autoUpdateTime:milli"`
}

func (s *AgentSession) SyncTitle() error {
	// Conditional UPDATE works on all three databases, including MySQL where
	// ON DUPLICATE KEY UPDATE does not support a WHERE clause.
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(s).Error; err != nil {
		return err
	}
	return DB.Model(&AgentSession{}).Where("user_id = ? AND session_id = ? AND revision < ?", s.UserID, s.SessionID, s.Revision).
		Updates(map[string]any{"title": s.Title, "revision": s.Revision}).Error
}

type AgentRequest struct {
	ID          int64 `gorm:"primaryKey"`
	UserID      int   `gorm:"uniqueIndex:agent_request_owner;index:agent_trace"`
	TokenID     int
	SessionID   string `gorm:"size:180"`
	TurnID      string `gorm:"size:180"`
	TraceID     string `gorm:"size:32;index:agent_trace"`
	RequestID   string `gorm:"size:128;uniqueIndex:agent_request_owner"`
	ModelName   string `gorm:"type:text"`
	ModelPreset string `gorm:"size:180"`
	Status      string `gorm:"size:16"`
	CreatedAt   int64  `gorm:"autoCreateTime:milli;index:agent_trace"`
	UpdatedAt   int64  `gorm:"autoUpdateTime:milli"`
}

func (r *AgentRequest) Start() error {
	r.Status = "pending"
	return DB.Create(r).Error
}

func (r *AgentRequest) Finish(success bool) error {
	status := "failed"
	if success {
		status = "success"
	}
	return DB.Model(r).Update("status", status).Error
}

func AgentTraceRequests(ctx context.Context, userID int, traceID string, since int64) ([]AgentRequest, error) {
	var rows []AgentRequest
	err := DB.WithContext(ctx).Where("user_id = ? AND trace_id = ? AND created_at >= ?", userID, traceID, since).Order("created_at, id").Find(&rows).Error
	return rows, err
}

func AgentMediaTasks(ctx context.Context, userID int, ids []string, since int64) ([]Task, error) {
	var tasks []Task
	for _, batch := range lo.Chunk(ids, logLinkBatchSize) {
		var rows []Task
		err := DB.WithContext(ctx).Select("task_id", "properties", "status", "submit_time").Where("user_id = ? AND task_id IN ? AND submit_time >= ?", userID, batch, since/1000).Find(&rows).Error
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, rows...)
	}
	return tasks, nil
}

func AgentEffectiveLogs(ctx context.Context, userID int, ids []string) ([]*Log, error) {
	var logs []*Log
	for _, batch := range lo.Chunk(ids, logLinkBatchSize) {
		var rows []*Log
		err := LOG_DB.WithContext(ctx).Where("user_id = ? AND request_id IN ? AND type IN ?", userID, batch, []int{LogTypeConsume, LogTypeRefund}).Order("created_at, id").Find(&rows).Error
		if err != nil {
			return nil, err
		}
		adjustments, err := billingEffectiveLogsForPage(ctx, rows)
		if err != nil {
			return nil, err
		}
		if err = projectBillingEffectiveLogs(rows, adjustments); err != nil {
			return nil, err
		}
		logs = append(logs, rows...)
	}
	return logs, nil
}
