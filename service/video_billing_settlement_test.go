package service

import (
	"bytes"
	"context"
	"github.com/QuantumNous/new-api/internal/testmedia"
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

func newVideoSettlementTask(t *testing.T, db *gorm.DB, quota int, vb model.VideoPerSecondBillingContext) *model.Task {
	t.Helper()
	user, token := seedWalletUserAndToken(t, db, 1_000_000)
	vb.Rates = map[string]billing_setting.VideoPerSecondRate{
		"720P":  {OutputPricePerSecond: .10, InputVideoPricePerSecond: .04},
		"1080P": {OutputPricePerSecond: .20, InputVideoPricePerSecond: .08},
	}
	vb.SentResolution, vb.PreConsumeQuota = "720P", quota
	return &model.Task{
		TaskID: "video-" + common.GetUUID(), Platform: "ali", UserId: user.Id,
		Group: "default", ChannelId: 11, Quota: quota, Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			BillingSource: BillingSourceWallet, TokenId: token.Id,
			BillingContext: &model.TaskBillingContext{
				GroupRatio: 1, OriginModelName: "happywan", VideoBilling: &vb,
			},
		},
	}
}

func assertVideoSettlementBalance(t *testing.T, db *gorm.DB, task *model.Task, quota int, entries int64) {
	t.Helper()
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, task.UserId).Error)
	require.NoError(t, db.First(&token, task.PrivateData.TokenId).Error)
	assert.Equal(t, quota, user.Quota)
	assert.Equal(t, quota, token.RemainQuota)
	var count int64
	require.NoError(t, db.Model(&model.BillingEntry{}).Where("request_id = ?", task.TaskID).Count(&count).Error)
	assert.Equal(t, entries, count)
}

func TestSettleVideoPerSecondTask_AliScenarios(t *testing.T) {
	for _, tc := range []struct {
		name, resolution, source, failure string
		reserved, reported, out, actualIn float64
		pre, want                         int
		entries                           int64
	}{
		{name: "supplement at actual resolution", resolution: "1080P", source: "upstream_usage", reserved: 4.35, reported: 4.35, out: 6.25, actualIn: 4.35, pre: 337_000, want: 799_000, entries: 1},
		{name: "exact precharge creates no delta", resolution: "720P", source: "upstream_usage", reserved: 2.5, reported: 2.5, out: 2, actualIn: 2.5, pre: 150_000, want: 150_000},
		{name: "zero upstream input falls back to local probe", resolution: "720P", source: "probed_input_media", reserved: 4.35, out: 7.5, actualIn: 4.35, pre: 1_587_000, want: 462_000, entries: 1},
		{name: "unverified OSS input retains precharge", resolution: "720P", reserved: 30, out: 5, pre: 850_000, want: 850_000, failure: "no trusted input video duration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBillingSettlementDB(t)
			vb := model.VideoPerSecondBillingContext{
				HasInputVideo: true, ProbedInputVideoSeconds: tc.reserved,
				PreConsumeInputSeconds: tc.reserved, InputDurationSource: "probed_input_media",
			}
			if tc.failure != "" {
				vb.ProbedInputVideoSeconds = 0
				vb.InputDurationSource = "oss_conservative_reserve"
			}
			task := newVideoSettlementTask(t, db, tc.pre, vb)
			require.NoError(t, db.Create(task).Error)
			var stale model.Task
			require.NoError(t, db.First(&stale, task.ID).Error)

			channel := &model.Channel{Id: task.ChannelId, Type: constant.ChannelTypeAli}
			result := &relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{
				Resolution: tc.resolution, OutputVideoSeconds: tc.out, HasOutputDuration: true,
				InputVideoSeconds: tc.reported, HasInputDuration: true,
			}}
			settleTaskBillingOnCompleteWithChannel(context.Background(), channel, nil, task, result)
			if tc.entries > 0 {
				settleTaskBillingOnCompleteWithChannel(context.Background(), channel, nil, &stale, result)
			}
			var saved model.Task
			require.NoError(t, db.First(&saved, task.ID).Error)
			assert.Equal(t, tc.want, saved.Quota)
			actual := saved.PrivateData.BillingContext.VideoBilling
			if tc.failure != "" {
				assert.Equal(t, "failed", actual.SettlementStatus)
				assert.Contains(t, actual.SettlementError, tc.failure)
			} else {
				assert.Equal(t, "settled", actual.SettlementStatus)
				assert.Equal(t, tc.resolution, actual.ActualResolution)
				assert.InDelta(t, tc.out, actual.ActualOutputSeconds, 1e-6)
				assert.InDelta(t, tc.actualIn, actual.ActualInputVideoSeconds, 1e-6)
				assert.Equal(t, tc.source, actual.ActualInputSource)
			}
			assertVideoSettlementBalance(t, db, task, 1_000_000+tc.pre-tc.want, tc.entries)
		})
	}
}

func TestSettleVideoPerSecondTask_Failures(t *testing.T) {
	t.Run("generation failure refunds wallet and token exactly once", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		task := newVideoSettlementTask(t, db, 337_000, model.VideoPerSecondBillingContext{HasInputVideo: true})
		task.Status = model.TaskStatusFailure
		require.NoError(t, db.Create(task).Error)
		stale := *task
		require.True(t, RefundTaskQuota(context.Background(), task, "generation failed"))
		require.True(t, RefundTaskQuota(context.Background(), &stale, "duplicate poll"))
		assert.Zero(t, task.Quota)
		assertVideoSettlementBalance(t, db, task, 1_337_000, 1)
	})
	t.Run("subscription supplement failure retains precharge", func(t *testing.T) {
		db := setupVideoBillingSettlementDB(t)
		task := newVideoSettlementTask(t, db, 337_000, model.VideoPerSecondBillingContext{HasInputVideo: true})
		sub := &model.UserSubscription{
			UserId: task.UserId, PlanId: 1, Status: "active", AmountTotal: 400_000, AmountUsed: 350_000,
			StartTime: time.Now().Add(-time.Hour).Unix(), EndTime: time.Now().Add(time.Hour).Unix(),
		}
		require.NoError(t, db.Create(sub).Error)
		task.PrivateData.BillingSource, task.PrivateData.SubscriptionId = BillingSourceSubscription, sub.Id
		require.NoError(t, db.Create(task).Error)
		settleTaskBillingOnCompleteWithChannel(context.Background(), &model.Channel{Type: constant.ChannelTypeAli}, nil, task,
			&relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{
				Resolution: "1080P", OutputVideoSeconds: 6.25, InputVideoSeconds: 4.35,
				HasOutputDuration: true, HasInputDuration: true,
			}})
		var saved model.Task
		require.NoError(t, db.First(&saved, task.ID).Error)
		assert.Equal(t, 337_000, saved.Quota)
		assert.Equal(t, "failed", saved.PrivateData.BillingContext.VideoBilling.SettlementStatus)
		assert.Contains(t, saved.PrivateData.BillingContext.VideoBilling.SettlementError, "delta settlement failed")
	})
}

func TestSettleVideoPerSecondTask_BGWHCMScenarios(t *testing.T) {
	mp4 := testmedia.MP4(1000, 7250, 0, 1920, 1080, true, 128*1024)
	var portalAuth, cdnAuth atomic.Bool
	useMockProbeTransport(t, map[string]http.Handler{
		"bgw.example.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			portalAuth.Store(r.Header.Get("Authorization") == "Bearer fixture-key")
			http.Redirect(w, r, "https://cdn.bgw.test/deliver.mp4", http.StatusFound)
		}),
		"cdn.bgw.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cdnAuth.Store(r.Header.Get("Authorization") != "")
			http.ServeContent(w, r, "deliver.mp4", time.Unix(0, 0), bytes.NewReader(mp4))
		}),
	})
	base := "https://bgw.example.test"
	channel := &model.Channel{Id: 11, Type: constant.ChannelTypeBGWHCM, BaseURL: &base, Key: "fixture-key"}
	for _, tc := range []struct {
		name, url, download, source, status string
		claimed                             float64
		want                                int
	}{
		{"prefer delivered clip", "", "/api/portal/tasks/t-1/download", "probed_output_media", "settled", 5, 725_000},
		{"fallback to reported seconds", "https://broken.bgw.test/v.mp4", "", "upstream_usage", "settled", 6.5, 325_000},
		{"both sources unavailable", "https://broken.bgw.test/v.mp4", "", "", "failed", 0, 250_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBillingSettlementDB(t)
			task := newVideoSettlementTask(t, db, 250_000, model.VideoPerSecondBillingContext{})
			task.Platform, task.PrivateData.Key = "bgwhcm", "fixture-key"
			task.PrivateData.BillingContext.OriginModelName = "wan3.0-video-720p"
			require.NoError(t, db.Create(task).Error)
			settleTaskBillingOnCompleteWithChannel(context.Background(), channel, nil, task,
				&relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{
					Resolution: "720P", RawOutputURL: tc.url, DownloadPath: tc.download,
					OutputVideoSeconds: tc.claimed, HasOutputDuration: tc.claimed > 0,
				}})
			var saved model.Task
			require.NoError(t, db.First(&saved, task.ID).Error)
			assert.Equal(t, tc.want, saved.Quota)
			assert.Equal(t, tc.status, saved.PrivateData.BillingContext.VideoBilling.SettlementStatus)
			assert.Equal(t, tc.source, saved.PrivateData.BillingContext.VideoBilling.OutputDurationSource)
		})
	}
	assert.True(t, portalAuth.Load())
	assert.False(t, cdnAuth.Load())
}

func TestSettleVideoPerSecondTask_BGWHCMHappyWanTrailingFrame(t *testing.T) {
	for _, tc := range []struct {
		name, upstream string
		ms             uint32
		want           int
		entries        int64
	}{
		{"standard", "happywan", 5042, 250000, 0},
		{"prime", "happywan-prime", 5042, 250000, 0},
		{"shorter clip", "happywan", 3042, 150000, 1},
		{"longer clip", "happywan", 6042, 300000, 1},
		{"outside tolerance", "happywan", 5043, 252150, 1},
		{"other model", "wan3.0-video", 5042, 252100, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVideoBillingSettlementDB(t)
			mp4 := testmedia.MP4(1000, tc.ms, 0, 1280, 720, true, 128*1024)
			useMockProbeTransport(t, map[string]http.Handler{
				"cdn.bgw.test": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.ServeContent(w, r, "clip.mp4", time.Unix(0, 0), bytes.NewReader(mp4))
				}),
			})
			task := newVideoSettlementTask(t, db, 250000, model.VideoPerSecondBillingContext{PreConsumeOutputSeconds: 5})
			task.Platform = "bgwhcm"
			task.Properties.UpstreamModelName = tc.upstream
			require.NoError(t, db.Create(task).Error)
			channel := &model.Channel{Id: 11, Type: constant.ChannelTypeBGWHCM}
			settleTaskBillingOnCompleteWithChannel(context.Background(), channel, nil, task,
				&relaycommon.TaskInfo{VideoUsage: &relaycommon.TaskVideoUsage{RawOutputURL: "https://cdn.bgw.test/clip.mp4"}})
			require.Equal(t, "settled", task.PrivateData.BillingContext.VideoBilling.SettlementStatus)
			assert.Equal(t, tc.want, task.Quota)
			assertVideoSettlementBalance(t, db, task, 1000000+250000-tc.want, tc.entries)
		})
	}
}
