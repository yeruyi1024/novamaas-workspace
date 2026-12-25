package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// HyImageOrder is a dispatch fence and a recovery journal. Never persist image
// bytes, prompts, signed URLs or channel credentials here.
type HyImageOrder struct {
	RequestID         string `json:"request_id" gorm:"type:varchar(64);primaryKey"`
	UpstreamRequestID string `json:"upstream_request_id" gorm:"type:varchar(128);index"`
	UserID            int    `json:"user_id"`
	TokenID           int    `json:"token_id"`
	ChannelID         int    `json:"channel_id"`
	Stage             string `json:"stage" gorm:"type:varchar(40);index"`
	Delivery          string `json:"delivery" gorm:"type:varchar(32)"`
	Funding           string `json:"funding" gorm:"type:varchar(16)"`
	OperationID       string `json:"operation_id" gorm:"type:varchar(64)"`
	SubscriptionID    int    `json:"subscription_id"`
	Reserved          int    `json:"reserved"`
	Actual            int    `json:"actual"`
	Tokens            int    `json:"tokens"`
	Quote             string `json:"quote" gorm:"type:text"`
	Evidence          string `json:"-" gorm:"type:text"`
	ReviewedBy        int    `json:"reviewed_by"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

type HyImageEvidence struct {
	Log  Log
	Cost CostAccountingInput
}

// Compare-and-swap before each non-repeatable action, including manual recovery.
func (o *HyImageOrder) Advance(next string) error {
	before := o.Stage
	o.Stage = next
	result := DB.Model(o).Where("stage = ?", before).Select("*").Omit("delivery").Updates(o)
	if result.Error != nil || result.RowsAffected != 1 {
		o.Stage = before
		if result.Error != nil {
			return result.Error
		}
		return ErrBillingConflict
	}
	return nil
}

func (o *HyImageOrder) SetDelivery(status string) error {
	return DB.Model(o).Update("delivery", status).Error
}

// Release only verified uncharged requests. No accounting repair may
// refund an order whose settlement has already started.
func (o *HyImageOrder) Release(actor int) error {
	return o.finish(actor, true)
}

// Settle commits the original frozen charge, token adjustment and recovery
// marker together. An interrupted operator retry cannot charge a second time.
func (o *HyImageOrder) Settle(actor int) error {
	return o.finish(actor, false)
}

func (o *HyImageOrder) finish(actor int, release bool) error {
	var token Token
	var credit int
	var updated HyImageOrder
	err := DB.Transaction(func(tx *gorm.DB) error {
		row := &updated
		if err := lockForUpdate(tx).Where("request_id = ?", o.RequestID).First(row).Error; err != nil {
			return err
		}
		if row.Reserved < 0 || row.Reserved > common.MaxQuota || row.Actual < 0 || row.Actual > row.Reserved {
			return ErrBillingConflict
		}
		next := "settled"
		if release {
			next = "released"
			switch row.Stage {
			case "released":
				return nil
			case "dispatched":
				if actor <= 0 || row.UpdatedAt > common.GetTimestamp()-1200 {
					return ErrBillingConflict
				}
			case "rejected":
			case "invalid_response", "partial", "upstream_unknown", "invalid_usage", "invalid_request_id", "invalid_output", "download_failed", "transport_failed":
				if actor <= 0 {
					return ErrBillingConflict
				}
			default:
				return ErrBillingConflict
			}
			if row.Actual != 0 {
				return ErrBillingConflict
			}
		} else {
			if row.Stage != "settling" && !(actor > 0 && row.Stage == "settlement_failed") {
				return ErrBillingConflict
			}
			if row.Evidence == "" || row.Tokens <= 0 || row.Tokens > common.HyImageMaxTokens || row.Actual != o.Actual {
				return ErrBillingConflict
			}
		}
		credit = row.Reserved - row.Actual
		switch row.Funding {
		case "wallet":
			if err := finishBillingOperationTx(tx, row.OperationID, row.UserID, int64(row.Actual), release); err != nil {
				return err
			}
		case "subscription":
			var record SubscriptionPreConsumeRecord
			if err := lockForUpdate(tx).Where("request_id = ?", row.RequestID).First(&record).Error; err != nil {
				return err
			}
			if record.Status != "consumed" || record.UserId != row.UserID || record.UserSubscriptionId != row.SubscriptionID || record.PreConsumed != int64(row.Reserved) {
				return ErrBillingConflict
			}
			if credit > 0 {
				r := tx.Model(&UserSubscription{}).Where("id = ? AND user_id = ? AND amount_used >= ? AND last_reset_time <= ?", row.SubscriptionID, row.UserID, row.Reserved, row.CreatedAt).Update("amount_used", gorm.Expr("amount_used - ?", credit))
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected != 1 {
					return ErrBillingConflict
				}
			}
			if release {
				if err := tx.Model(&record).Update("status", "refunded").Error; err != nil {
					return err
				}
			}
		case "free":
			if row.Reserved != 0 || !release {
				return ErrBillingConflict
			}
		default:
			return ErrBillingConflict
		}
		if credit > 0 {
			if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", row.TokenID, row.UserID).First(&token).Error; err != nil {
				return err
			}
			if err := tx.Model(&token).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", credit), "used_quota": gorm.Expr("used_quota - ?", credit)}).Error; err != nil {
				return err
			}
		}
		if !release {
			if err := tx.Model(&User{}).Where("id = ?", row.UserID).Updates(map[string]any{"used_quota": gorm.Expr("used_quota + ?", row.Actual), "request_count": gorm.Expr("request_count + 1")}).Error; err != nil {
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", row.ChannelID).Update("used_quota", gorm.Expr("used_quota + ?", row.Actual)).Error; err != nil {
				return err
			}
		}
		r := tx.Model(row).Where("stage = ?", row.Stage).Updates(map[string]any{"stage": next, "reviewed_by": actor})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrBillingConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	*o = updated
	_ = invalidateUserCache(o.UserID)
	if common.RedisEnabled && token.Key != "" {
		if _, e := cacheApplyTokenQuotaDelta(token.Id, token.Key, int64(credit)); e != nil {
			common.SysError("hy-image token cache refresh failed")
		}
	}
	return nil
}

// WriteEvidence repairs only missing accounting records. Never settle or
// generate an image from a recovery action.
func (o *HyImageOrder) WriteEvidence(actor int) error {
	// A crash between writes may leave a stale recording claim. Reclaim
	// with a distinct stage so simultaneous repair requests cannot both win.
	if actor > 0 && o.Stage == "recording" && o.UpdatedAt <= common.GetTimestamp()-1200 {
		if err := o.Advance("log_failed"); err != nil {
			return err
		}
	}
	if o.Stage != "settled" && o.Stage != "log_failed" && o.Stage != "cost_failed" {
		return ErrBillingConflict
	}
	repair := o.Stage != "settled"
	var evidence HyImageEvidence
	if err := common.UnmarshalJsonStr(o.Evidence, &evidence); err != nil {
		return err
	}
	log := &evidence.Log
	if log.RequestId != o.RequestID || log.Quota != o.Actual || log.UserId != o.UserID || log.Type != LogTypeConsume {
		return ErrBillingConflict
	}
	o.ReviewedBy = actor
	if err := o.Advance("recording"); err != nil {
		return err
	}
	var err error
	if repair {
		var records []Log
		err = LOG_DB.Where("request_id = ? AND type = ?", o.RequestID, LogTypeConsume).Limit(2).Find(&records).Error
		if err == nil && len(records) > 0 {
			if len(records) != 1 || records[0].Quota != o.Actual || records[0].UserId != o.UserID || records[0].ChannelId != o.ChannelID || records[0].TokenId != o.TokenID {
				err = ErrBillingConflict
			} else {
				log = &records[0]
			}
		} else if err == nil {
			err = createLog(log)
		}
	} else {
		err = createLog(log)
	}
	if err != nil {
		return errors.Join(err, o.Advance("log_failed"))
	}
	if err = RecordCostAccountingSnapshot(log, &evidence.Cost); err != nil {
		return errors.Join(err, o.Advance("cost_failed"))
	}
	o.Evidence = ""
	if err = o.Advance("complete"); err != nil {
		return err
	}
	ExportConsumeLog(log)
	return nil
}
