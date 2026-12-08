package service

import (
	"bytes"
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoBillingSettlementDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Task{},
		&model.Channel{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.BillingAccount{},
		&model.BillingAccountEvent{},
		&model.BillingEntry{},
		&model.BillingHour{},
		&model.BillingOperation{},
		&model.BillingStatement{},
		&model.UserSubscription{},
		&model.CostAccountingSnapshot{},
	))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevDBType := common.MainDatabaseType()
	prevCache, prevRedis, prevBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	prevQuotaPerUnit := common.QuotaPerUnit

	model.DB, model.LOG_DB = db, db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.QuotaPerUnit = 500000

	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.SetMainDatabaseType(prevDBType)
		common.MemoryCacheEnabled = prevCache
		common.RedisEnabled = prevRedis
		common.BatchUpdateEnabled = prevBatch
		common.QuotaPerUnit = prevQuotaPerUnit
		_ = sqlDB.Close()
	})
	return db
}

func seedWalletUserAndToken(t *testing.T, db *gorm.DB, quota int) (*model.User, *model.Token) {
	t.Helper()
	user := &model.User{
		Username: "video_billing_user",
		Group:    "default",
		Status:   common.UserStatusEnabled,
		Quota:    quota,
	}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{
		UserId:         user.Id,
		Key:            "tok-video-settle",
		Name:           "video-token",
		Status:         common.TokenStatusEnabled,
		RemainQuota:    quota,
		UnlimitedQuota: false,
		Group:          "default",
	}
	require.NoError(t, db.Create(token).Error)
	return user, token
}

func mustVideoQuota(t *testing.T, outSec, inSec float64, hasInput bool, rate billing_setting.VideoPerSecondRate, groupRatio float64) int {
	t.Helper()
	q, clamp, err := billing_setting.CalculateVideoPerSecondQuota(outSec, inSec, hasInput, rate, groupRatio)
	require.NoError(t, err)
	require.Nil(t, clamp)
	return q
}

func TestSettleVideoPerSecondTask_AliScenarios(t *testing.T) {
	rate720 := billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04}
	rate1080 := billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08}
	rates := map[string]billing_setting.VideoPerSecondRate{
		"720P":  rate720,
		"1080P": rate1080,
	}

	t.Run("fractional output + input video settles delta accurately and idempotently on duplicate poll", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 10_000_000)

		// Pre-consumed: 5s output + 4.35s input @ 720P ($0.50 + $0.174 = $0.674 = 337,000)
		preQuota := mustVideoQuota(t, 5.0, 4.35, true, rate720, 1.0)
		assert.Equal(t, 337_000, preQuota)

		task := &model.Task{
			TaskID:    "task_ali_frac",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					PerCallBilling:  false,
					CostDiscount:    "0.5",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						RequestedOutputSeconds:  5.0,
						PreConsumeOutputSeconds: 5.0,
						HasInputVideo:           true,
						InputVideoCount:         1,
						ProbedInputVideoSeconds: 4.35,
						PreConsumeInputSeconds:  4.35,
						InputDurationSource:     "probed_input_media",
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		// Actual: 6.25s output + 4.35s input @ 1080P ($1.25 + $0.348 = $1.598 = 799,000) -> supplement +462,000
		ch := &model.Channel{Id: 11, Type: constant.ChannelTypeAli}
		taskResult := &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			Url:    "https://dashscope.example.test/out.mp4",
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 6.25,
				HasOutputDuration:  true,
				InputVideoSeconds:  4.35,
				HasInputDuration:   true,
				Resolution:         "1080P",
				RawOutputURL:       "https://dashscope.example.test/out.mp4",
			},
		}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, taskResult)

		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, 799_000, reloadedTask.Quota)
		require.NotNil(t, reloadedTask.PrivateData.BillingContext.VideoBilling)
		vb := reloadedTask.PrivateData.BillingContext.VideoBilling
		assert.Equal(t, "settled", vb.SettlementStatus)
		assert.Equal(t, "1080P", vb.ActualResolution)
		assert.InDelta(t, 6.25, vb.ActualOutputSeconds, 1e-6)
		assert.InDelta(t, 4.35, vb.ActualInputVideoSeconds, 1e-6)
		assert.Equal(t, "upstream_usage", vb.OutputDurationSource)
		assert.Equal(t, "upstream_usage", vb.ActualInputSource)

		var reloadedUser model.User
		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, 10_000_000-462_000, reloadedUser.Quota)

		// Duplicate settlement call (both reloaded and stale pre-settlement snapshot) must be a strict ledger no-op.
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, &reloadedTask, taskResult)
		staleCopy := *task
		staleCopy.Quota = preQuota
		staleVB := *task.PrivateData.BillingContext.VideoBilling
		staleVB.SettlementStatus = ""
		staleBC := *task.PrivateData.BillingContext
		staleBC.VideoBilling = &staleVB
		staleCopy.PrivateData.BillingContext = &staleBC
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, &staleCopy, taskResult)

		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, 10_000_000-462_000, reloadedUser.Quota)

		var reloadedToken model.Token
		require.NoError(t, db.First(&reloadedToken, token.Id).Error)
		assert.Equal(t, 10_000_000-462_000, reloadedToken.RemainQuota)

		var entryCount int64
		require.NoError(t, db.Model(&model.BillingEntry{}).Where("request_id = ?", task.TaskID).Count(&entryCount).Error)
		assert.Equal(t, int64(1), entryCount, "billing ledger must record exactly one settlement adjustment")

		var logCount int64
		require.NoError(t, db.Model(&model.Log{}).Count(&logCount).Error)
		assert.Equal(t, int64(1), logCount)
	})

	t.Run("exact 5s input + 2s output bills 150000 quota with zero redundant ledger entry", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 1_000_000)

		// 5s input * $0.02/s + 2s output * $0.10/s = $0.30 = 150,000 quota
		rate := billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.02}
		preQuota := mustVideoQuota(t, 2.0, 5.0, true, rate, 1.0)
		assert.Equal(t, 150_000, preQuota)

		task := &model.Task{
			TaskID:    "task_ali_5in_2out",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   map[string]billing_setting.VideoPerSecondRate{"720P": rate},
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 2.0,
						HasInputVideo:           true,
						InputVideoCount:         1,
						ProbedInputVideoSeconds: 5.0,
						PreConsumeInputSeconds:  5.0,
						InputDurationSource:     "probed_input_media",
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		ch := &model.Channel{Id: 11, Type: constant.ChannelTypeAli}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 2.0,
				HasOutputDuration:  true,
				InputVideoSeconds:  5.0,
				HasInputDuration:   true,
				Resolution:         "720P",
			},
		})

		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, 150_000, reloadedTask.Quota)
		assert.Equal(t, "settled", reloadedTask.PrivateData.BillingContext.VideoBilling.SettlementStatus)
		var entryCount int64
		require.NoError(t, db.Model(&model.BillingEntry{}).Where("request_id = ?", task.TaskID).Count(&entryCount).Error)
		assert.Equal(t, int64(0), entryCount, "exact pre-consume match must not append extra ledger delta")
	})

	t.Run("supplier returning 0 input_video_duration still bills NovaMaaS probed input duration", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 10_000_000)

		// Auto duration (-1) pre-consumed 30s output + 4.35s probed input @ 720P ($3.00 + $0.174 = $3.174 = 1,587,000)
		preQuota := mustVideoQuota(t, 30.0, 4.35, true, rate720, 1.0)
		assert.Equal(t, 1_587_000, preQuota)

		task := &model.Task{
			TaskID:    "task_ali_vendor_free_input",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						OutputAutoDuration:      true,
						PreConsumeOutputSeconds: 30.0,
						HasInputVideo:           true,
						InputVideoCount:         1,
						ProbedInputVideoSeconds: 4.35,
						PreConsumeInputSeconds:  4.35,
						InputDurationSource:     "probed_input_media",
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		// Vendor returns 7.5s output and 0.0 input_video_duration (vendor doesn't charge input).
		// NovaMaaS MUST charge 7.5s output + 4.35s probed input = $0.75 + $0.174 = $0.924 = 462,000!
		ch := &model.Channel{Id: 11, Type: constant.ChannelTypeAli}
		taskResult := &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			Url:    "https://dashscope.example.test/out.mp4",
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 7.5,
				HasOutputDuration:  true,
				InputVideoSeconds:  0.0,
				HasInputDuration:   true,
				Resolution:         "720P",
			},
		}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, taskResult)

		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, 462_000, reloadedTask.Quota)
		vb := reloadedTask.PrivateData.BillingContext.VideoBilling
		assert.Equal(t, "settled", vb.SettlementStatus)
		assert.InDelta(t, 4.35, vb.ActualInputVideoSeconds, 1e-6)
		assert.Equal(t, "probed_input_media", vb.ActualInputSource)

		// Excess refunded: 1,587,000 - 462,000 = 1,125,000
		var reloadedUser model.User
		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, 10_000_000+1_125_000, reloadedUser.Quota)
	})

	t.Run("oss:// input video without trusted completion input duration fails explicitly instead of billing free", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 10_000_000)

		preQuota := mustVideoQuota(t, 5.0, 30.0, true, rate720, 1.0)
		task := &model.Task{
			TaskID:    "task_ali_oss_missing_usage",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						HasInputVideo:           true,
						InputVideoCount:         1,
						PreConsumeInputSeconds:  30.0,
						InputDurationSource:     "oss_conservative_reserve",
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		ch := &model.Channel{Id: 11, Type: constant.ChannelTypeAli}
		taskResult := &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			Url:    "https://dashscope.example.test/out.mp4",
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 5.0,
				HasOutputDuration:  true,
				InputVideoSeconds:  0.0,
				HasInputDuration:   true,
				Resolution:         "720P",
			},
		}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, taskResult)

		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, preQuota, reloadedTask.Quota, "pre-consume must be retained on explicit settlement failure")
		vb := reloadedTask.PrivateData.BillingContext.VideoBilling
		assert.Equal(t, "failed", vb.SettlementStatus)
		assert.Contains(t, vb.SettlementError, "no trusted input video duration")

		var reloadedUser model.User
		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, 10_000_000, reloadedUser.Quota, "wallet must not be refunded to free")
	})

	t.Run("failure refund returns full output + input pre-consume once only", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 5_000_000)

		preQuota := mustVideoQuota(t, 5.0, 4.35, true, rate720, 1.0)
		task := &model.Task{
			TaskID:    "task_ali_failed",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusFailure,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						HasInputVideo:           true,
						ProbedInputVideoSeconds: 4.35,
						PreConsumeInputSeconds:  4.35,
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		staleTask := *task
		assert.True(t, RefundTaskQuota(context.Background(), task, "upstream failed"))
		assert.Equal(t, 0, task.Quota)

		// Second refund attempt (both zeroed task and stale pre-refund copy) must not double-credit or double-log.
		assert.True(t, RefundTaskQuota(context.Background(), task, "duplicate poll"))
		assert.True(t, RefundTaskQuota(context.Background(), &staleTask, "stale duplicate poll"))

		var reloadedUser model.User
		require.NoError(t, db.First(&reloadedUser, user.Id).Error)
		assert.Equal(t, 5_000_000+preQuota, reloadedUser.Quota)

		var reloadedToken model.Token
		require.NoError(t, db.First(&reloadedToken, token.Id).Error)
		assert.Equal(t, 5_000_000+preQuota, reloadedToken.RemainQuota)

		var entryCount int64
		require.NoError(t, db.Model(&model.BillingEntry{}).Where("request_id = ?", task.TaskID).Count(&entryCount).Error)
		assert.Equal(t, int64(1), entryCount, "billing ledger must record exactly one refund entry")

		var logCount int64
		require.NoError(t, db.Model(&model.Log{}).Count(&logCount).Error)
		assert.Equal(t, int64(1), logCount)
	})

	t.Run("subscription delta settlement failure retains pre-consume and records explicit error", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 1_000_000)
		sub := &model.UserSubscription{
			UserId:      user.Id,
			PlanId:      1,
			Status:      "active",
			AmountTotal: 400_000,
			AmountUsed:  350_000, // Only 50,000 remaining; positive delta of +462,000 must fail!
			StartTime:   time.Now().Add(-time.Hour).Unix(),
			EndTime:     time.Now().Add(time.Hour).Unix(),
		}
		require.NoError(t, db.Create(sub).Error)

		preQuota := mustVideoQuota(t, 5.0, 4.35, true, rate720, 1.0) // 337,000
		task := &model.Task{
			TaskID:    "task_sub_delta_fail",
			Platform:  "ali",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 11,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource:  BillingSourceSubscription,
				SubscriptionId: sub.Id,
				TokenId:        token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "happywan",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						HasInputVideo:           true,
						ProbedInputVideoSeconds: 4.35,
						PreConsumeInputSeconds:  4.35,
						InputDurationSource:     "probed_input_media",
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		ch := &model.Channel{Id: 11, Type: constant.ChannelTypeAli}
		taskResult := &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 6.25,
				HasOutputDuration:  true,
				InputVideoSeconds:  4.35,
				HasInputDuration:   true,
				Resolution:         "1080P",
			},
		}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, taskResult)

		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, preQuota, reloadedTask.Quota, "task.Quota must stay at pre-consume on delta failure")
		vb := reloadedTask.PrivateData.BillingContext.VideoBilling
		assert.Equal(t, "failed", vb.SettlementStatus)
		assert.Contains(t, vb.SettlementError, "delta settlement failed")
	})
}

func TestSettleVideoPerSecondTask_BGWHCMScenarios(t *testing.T) {
	rate720 := billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.10, InputVideoPricePerSecond: 0.04}
	rate1080 := billing_setting.VideoPerSecondRate{OutputPricePerSecond: 0.20, InputVideoPricePerSecond: 0.08}
	rates := map[string]billing_setting.VideoPerSecondRate{
		"720P":  rate720,
		"1080P": rate1080,
	}

	t.Run("probes authenticated download_path MP4 and settles exact fractional duration and actual dimensions", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 10_000_000)

		mp4Bytes := buildServiceTestMP4(t, 1000, 7250, 1920, 1080, true, 128*1024)
		var portalSawAuth atomic.Bool
		var cdnSawAuth atomic.Bool

		useMockProbeTransport(t, map[string]http.Handler{
			"bgw.example.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "Bearer bgw-secret-key" {
					portalSawAuth.Store(true)
				}
				http.Redirect(w, r, "https://cdn.bgw.test/deliver.mp4", http.StatusFound)
			}),
			"cdn.bgw.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					cdnSawAuth.Store(true)
				}
				http.ServeContent(w, r, "deliver.mp4", time.Unix(0, 0), bytes.NewReader(mp4Bytes))
			}),
		})

		baseURL := "https://bgw.example.test"
		ch := &model.Channel{Id: 22, Type: constant.ChannelTypeBGWHCM, BaseURL: &baseURL, Key: "bgw-secret-key"}
		preQuota := mustVideoQuota(t, 5.0, 0, false, rate720, 1.0) // 250,000

		task := &model.Task{
			TaskID:    "task_bgw_probe",
			Platform:  "bgwhcm",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 22,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				Key:           "bgw-secret-key",
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "wan3.0-video-720p",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						HasInputVideo:           false,
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(task).Error)

		taskResult := &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 5.0,
				HasOutputDuration:  true,
				Resolution:         "720P",
				DownloadPath:       "/api/portal/tasks/t-1/download",
			},
		}
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, task, taskResult)

		// Probed MP4 is 7.25s at 1920x1080 (1080P): 7.25 * $0.20 = $1.45 = 725,000
		var reloadedTask model.Task
		require.NoError(t, db.First(&reloadedTask, task.ID).Error)
		assert.Equal(t, 725_000, reloadedTask.Quota)
		vb := reloadedTask.PrivateData.BillingContext.VideoBilling
		assert.Equal(t, "settled", vb.SettlementStatus)
		assert.Equal(t, "probed_output_media", vb.OutputDurationSource)
		assert.Equal(t, "1080P", vb.ActualResolution)
		assert.InDelta(t, 7.25, vb.ActualOutputSeconds, 1e-6)
		assert.True(t, portalSawAuth.Load())
		assert.False(t, cdnSawAuth.Load())
	})

	t.Run("falls back to tasks[0].seconds when probe fails, and fails explicitly if both unavailable", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		user, token := seedWalletUserAndToken(t, db, 10_000_000)

		useMockProbeTransport(t, map[string]http.Handler{
			"broken.bgw.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			}),
		})

		baseURL := "https://broken.bgw.test"
		ch := &model.Channel{Id: 23, Type: constant.ChannelTypeBGWHCM, BaseURL: &baseURL, Key: "k"}
		preQuota := mustVideoQuota(t, 5.0, 0, false, rate720, 1.0) // 250,000

		// Case 1: probe fails, tasks[0].seconds = 6.5 -> settles to 6.5 * $0.10 = 325,000
		taskFallback := &model.Task{
			TaskID:    "task_bgw_fallback",
			Platform:  "bgwhcm",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 23,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "wan3.0-video-720p",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(taskFallback).Error)
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, taskFallback, &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			VideoUsage: &relaycommon.TaskVideoUsage{
				OutputVideoSeconds: 6.5,
				HasOutputDuration:  true,
				Resolution:         "720P",
				RawOutputURL:       "https://broken.bgw.test/v.mp4",
			},
		})
		var reloadedFallback model.Task
		require.NoError(t, db.First(&reloadedFallback, taskFallback.ID).Error)
		assert.Equal(t, 325_000, reloadedFallback.Quota)
		assert.Equal(t, "settled", reloadedFallback.PrivateData.BillingContext.VideoBilling.SettlementStatus)
		assert.Equal(t, "upstream_usage", reloadedFallback.PrivateData.BillingContext.VideoBilling.OutputDurationSource)

		// Case 2: probe fails AND tasks[0].seconds missing -> explicit failure, pre-consume retained
		taskMissing := &model.Task{
			TaskID:    "task_bgw_missing",
			Platform:  "bgwhcm",
			UserId:    user.Id,
			Group:     "default",
			ChannelId: 23,
			Quota:     preQuota,
			Status:    model.TaskStatusSuccess,
			PrivateData: model.TaskPrivateData{
				BillingSource: BillingSourceWallet,
				TokenId:       token.Id,
				BillingContext: &model.TaskBillingContext{
					GroupRatio:      1.0,
					OriginModelName: "wan3.0-video-720p",
					VideoBilling: &model.VideoPerSecondBillingContext{
						Rates:                   rates,
						SentResolution:          "720P",
						PreConsumeOutputSeconds: 5.0,
						PreConsumeQuota:         preQuota,
					},
				},
			},
		}
		require.NoError(t, db.Create(taskMissing).Error)
		settleTaskBillingOnCompleteWithChannel(context.Background(), ch, nil, taskMissing, &relaycommon.TaskInfo{
			Status: model.TaskStatusSuccess,
			VideoUsage: &relaycommon.TaskVideoUsage{
				RawOutputURL: "https://broken.bgw.test/v.mp4",
			},
		})
		var reloadedMissing model.Task
		require.NoError(t, db.First(&reloadedMissing, taskMissing.ID).Error)
		assert.Equal(t, preQuota, reloadedMissing.Quota)
		assert.Equal(t, "failed", reloadedMissing.PrivateData.BillingContext.VideoBilling.SettlementStatus)
	})
}
