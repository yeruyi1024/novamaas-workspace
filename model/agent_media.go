package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const AgentImagePlatform = "agent-image"

// AgentSubmission stores the idempotency receipt and private queue payload.
// Task remains the authority for lifecycle, ownership and result status.
type AgentSubmission struct {
	KeyHash     string `gorm:"primaryKey;size:64"`
	Digest      string `gorm:"size:64"`
	UserID      int    `gorm:"index:idx_agent_owner"`
	TaskID      string `gorm:"size:191;index:idx_agent_owner"`
	Kind        string `gorm:"size:16"`
	RequestID   string `gorm:"size:128"`
	Path        string
	ContentType string
	ClientIP    string
	Payload     []byte
	CreatedAt   int64
}

func (s *AgentSubmission) Reserve(task *Task) (bool, error) {
	err := DB.Transaction(func(tx *gorm.DB) error {
		// A no-op upsert can report one affected row with MySQL clientFoundRows.
		// Only a successful insert gives this request permission to dispatch.
		if err := tx.Create(s).Error; err != nil {
			return err
		}
		if task != nil {
			return tx.Create(task).Error
		}
		return nil
	})
	if err == nil {
		return true, nil
	}
	var existing AgentSubmission
	if DB.Select("key_hash").Where("key_hash = ? AND user_id = ?", s.KeyHash, s.UserID).First(&existing).Error == nil {
		return false, nil
	}
	return false, err
}

func AgentMediaTask(userID int, id, kind string) (*Task, error) {
	var t Task
	q := DB.Model(&AgentSubmission{}).Select("task_id").Where("user_id = ? AND task_id = ? AND kind = ?", userID, id, kind)
	err := DB.Where("user_id = ? AND task_id IN (?)", userID, q).First(&t).Error
	if err != nil {
		return nil, err
	}
	if (t.Platform == AgentImagePlatform) != (kind == "image") {
		return nil, gorm.ErrRecordNotFound
	}
	return &t, nil
}

func ClaimAgentImage(id string) (*Task, *AgentSubmission, error) {
	var t Task
	var s AgentSubmission
	err := DB.Transaction(func(tx *gorm.DB) error {
		q := tx.Where("task_id = ? AND platform = ? AND status = ?", id, AgentImagePlatform, TaskStatusQueued)
		if err := q.First(&t).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND task_id = ?", t.UserId, id).First(&s).Error; err != nil {
			return err
		}
		t.StartTime = common.GetTimestamp()
		t.Status = TaskStatusInProgress
		res := tx.Model(&Task{}).Where("id = ? AND status = ?", t.ID, TaskStatusQueued).Updates(map[string]any{"status": t.Status, "start_time": t.StartTime})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("already claimed")
		}
		return nil
	})
	return &t, &s, err
}

func FinishAgentImage(t *Task) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		r := tx.Model(&Task{}).Where("id = ? AND status = ?", t.ID, TaskStatusInProgress).Updates(map[string]any{"status": t.Status, "finish_time": common.GetTimestamp(), "progress": "100%", "fail_reason": t.FailReason, "data": t.Data, "quota": t.Quota, "channel_id": t.ChannelId, "group": t.Group, "private_data": t.PrivateData})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errors.New("task is no longer running")
		}
		var receipt AgentSubmission
		if err := tx.Omit("payload").Where("task_id = ? AND user_id = ?", t.TaskID, t.UserId).First(&receipt).Error; err != nil {
			return err
		}
		status := "failed"
		if t.Status == TaskStatusSuccess {
			status = "success"
		}
		if err := tx.Model(&AgentRequest{}).Where("user_id = ? AND request_id = ?", t.UserId, receipt.RequestID).Update("status", status).Error; err != nil {
			return err
		}
		if t.Properties.OriginModelName == common.HyImageModel {
			delivery := "task_failed"
			if t.Status == TaskStatusSuccess {
				delivery = "delivered"
			}
			if err := tx.Model(&HyImageOrder{}).Where("request_id = ? AND user_id = ?", receipt.RequestID, t.UserId).Update("delivery", delivery).Error; err != nil {
				return err
			}
		}
		return tx.Model(&receipt).Update("payload", nil).Error
	})
}
