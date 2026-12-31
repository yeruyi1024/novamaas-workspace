package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	b "github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMediaTaskUsesFrozenQuoteAndSingleDelta(t *testing.T) {
	for _, tc := range []struct {
		name    string
		out     float64
		price   string
		target  int
		entries int64
		status  string
	}{
		{"partial", 2.5, "0.40", 89286, 1, "settled"},
		{"supplement", 5, "0.40", 160714, 1, "settled"},
		{"missing", 0, "0.40", 100000, 0, "review"},
		{"negative", -1, "0.40", 100000, 0, "review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBillingSettlementDB(t)
			task := newVideoSettlementTask(t, db, 100000, model.VideoPerSecondBillingContext{})
			bc := task.PrivateData.BillingContext
			bc.VideoBilling = nil
			bc.MediaBilling = &relaycommon.MediaBilling{
				Pricing:  b.MediaPricing{Mode: b.MediaIO, Currency: "CNY", Rates: []b.MediaRate{{Price: tc.price, Input: common.GetPointer("0.20")}}},
				Reserved: relaycommon.MediaUsage{Reference: common.GetPointer(true)}, Sale: 1, Time: 1, QuotaPerUSD: 500000, CNYPerUSD: 7,
			}
			require.NoError(t, db.Create(task).Error)
			var stale model.Task
			require.NoError(t, db.First(&stale, task.ID).Error)
			result := &relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{HasInputDuration: true, InputVideoSeconds: 1.25, HasOutputDuration: true, OutputVideoSeconds: tc.out}}
			settleTaskBillingOnComplete(context.Background(), nil, task, result)
			settleTaskBillingOnComplete(context.Background(), nil, &stale, result)
			assert.Equal(t, tc.status, bc.MediaBilling.Status)
			assert.Equal(t, tc.target, task.Quota)
			assertVideoSettlementBalance(t, db, task, 1100000-tc.target, tc.entries)
		})
	}
}
