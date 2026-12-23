package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func HasAgentUsage(ctx context.Context, userID, tokenID int) (bool, error) {
	var row Log
	err := LOG_DB.WithContext(ctx).Select("user_id").Where("user_id = ? AND token_id = ? AND type IN ?", userID, tokenID, []int{LogTypeConsume, LogTypeRefund}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// WalkAgentCharges uses the same settled records for the overview, the log
// page and its counters. The owner is set by the controller, never the URL.
func WalkAgentCharges(ctx context.Context, filter CostAccountingFilter, visit func(*Log, bool) error) error {
	if filter.UserID <= 0 || filter.StartTimestamp <= 0 || filter.EndTimestamp < filter.StartTimestamp || filter.EndTimestamp-filter.StartTimestamp > int64(32*24*time.Hour/time.Second) {
		return errors.New("invalid Agent usage window")
	}
	token, err := GetAgentToken(filter.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	filter.IncludeBillingCorrections = false
	filter.Username = ""
	filter.ChannelID = 0
	changes, err := billingEffectiveLogs(ctx, filter)
	if err != nil {
		return err
	}
	corrected := make(map[billingEffectiveLogKey]billingEffectiveLog, len(changes))
	for _, change := range changes {
		corrected[billingLogIdentity(&change.Original)] = change
	}
	var pending []string
	if err = DB.WithContext(ctx).Model(&Task{}).Where("user_id = ? AND status NOT IN ?", filter.UserID, []string{TaskStatusSuccess, TaskStatusFailure}).Pluck("task_id", &pending).Error; err != nil {
		return err
	}
	unsettled := make(map[string]bool, len(pending))
	for _, id := range pending {
		if id != "" {
			unsettled[id] = true
		}
	}
	group := filter.Group
	filter.Group = ""
	query, err := applyLogStatisticsFilter(LOG_DB.WithContext(ctx).Model(&Log{}), filter)
	if err != nil {
		return err
	}
	query = query.Where("token_id = ? AND type IN ?", token.Id, []int{LogTypeConsume, LogTypeRefund})
	order := "created_at DESC, id DESC"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	rows, err := query.Order(order).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	calls := map[string]bool{}
	for rows.Next() {
		var row Log
		if err = query.ScanRows(rows, &row); err != nil {
			return err
		}
		if change, ok := corrected[billingLogIdentity(&row)]; ok {
			if err = projectBillingEffectiveLogs([]*Log{&row}, []billingEffectiveLog{change}); err != nil {
				return err
			}
		}
		if group != "" && row.Group != group {
			continue
		}
		var meta struct {
			Task   string `json:"task_id"`
			Actual *int64 `json:"actual_quota"`
			Pre    *int64 `json:"pre_consumed_quota"`
		}
		if row.Other != "" {
			_ = common.UnmarshalJsonStr(row.Other, &meta)
		}
		if unsettled[meta.Task] {
			continue
		}
		key := "request:" + row.RequestId
		if meta.Task != "" {
			key = "task:" + meta.Task
		} else if row.RequestId == "" {
			key = fmt.Sprintf("legacy:%d:%d", row.CreatedAt, row.Id)
		}
		call := row.Type == LogTypeConsume && !(meta.Actual != nil && meta.Pre != nil) && !calls[key]
		if call {
			calls[key] = true
		}
		if err = visit(&row, call); err != nil {
			return err
		}
	}
	return rows.Err()
}

func AgentChargePage(ctx context.Context, f CostAccountingFilter, offset, limit int) ([]*Log, LogStatistics, error) {
	items := []*Log{}
	stat := LogStatistics{}
	err := WalkAgentCharges(ctx, f, func(l *Log, call bool) error {
		if stat.Records >= int64(offset) && len(items) < limit {
			items = append(items, l)
		}
		stat.Records++
		if call {
			stat.Requests++
		}
		delta := int64(l.Quota)
		if l.Type == LogTypeRefund {
			delta = -delta
		}
		var err error
		stat.Quota, err = billingProjectionQuotaTotal(stat.Quota, delta)
		return err
	})
	if err != nil {
		return nil, stat, err
	}
	formatUserLogs(items, offset)
	return items, stat, nil
}
