package assetlibrary

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAssetDeletionKeepsLateIDsAndRetriesBeforeCleaningSource(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	var attempts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		w.Header().Set("Content-Type", "application/json")
		code := http.StatusNotFound
		switch attempts.Add(1) {
		case 1:
			code = http.StatusInternalServerError
		case 2:
			code = http.StatusForbidden
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, "{\"error\":{\"code\":\"AssetNotFound\",\"message\":\"request 404; asset not found in cache\"}}")
	}))
	t.Cleanup(upstream.Close)
	for _, channel := range []int{7191, 7192} {
		seedSyncChannel(t, channel, 1000000, model.AssetChannelProtocolYoufangREST, upstream.URL)
		require.NoError(t, db.Model(&model.AssetChannelConfig{}).Where("channel_id = ?", channel).Update("enabled", false).Error)
	}
	source := model.StorageObject{ObjectID: "delete-source", Purpose: model.StorageObjectPurposeAssetLibrary, Status: model.StorageObjectStatusUploaded}
	require.NoError(t, db.Create(&source).Error)
	asset := model.MediaAsset{PublicID: "delete-material", OwnerUserID: 42, StorageObjectID: source.ID, Status: model.AssetStatusProcessing}
	require.NoError(t, db.Create(&asset).Error)
	now := common.GetTimestamp()
	replicas := []model.AssetReplica{
		{AssetID: asset.ID, ChannelID: 7191, Operation: model.AssetReplicaOperationSync, Status: model.AssetReplicaStatusActive, UpstreamAssetID: "known-id"},
		{AssetID: asset.ID, ChannelID: 7192, Operation: model.AssetReplicaOperationSync, Status: model.AssetReplicaStatusSyncing, LockedBy: "creating", LeaseUntil: now + 120},
	}
	require.NoError(t, db.Create(&replicas).Error)
	require.NoError(t, DeleteAsset(asset.PublicID, 42, false, 0))
	require.NoError(t, db.First(&source, source.ID).Error)
	assert.Equal(t, model.StorageObjectStatusUploaded, source.Status, "live creation still needs its source")
	require.NoError(t, model.FinishAssetReplicaSubmission(replicas[1].ID, "creating", "late-id", now+8))

	for step, channel := range []int{7191, 7191, 7191, 7192} {
		candidates, err := model.ListDueAssetReplicas(now, channel, model.AssetReplicaWorkloadMaintenance, 5)
		require.NoError(t, err)
		require.Len(t, candidates, 1)
		replica := candidates[0]
		claimed, err := model.ClaimAssetReplica(replica, now, now+120, "deleting")
		require.NoError(t, err)
		require.True(t, claimed)
		assert.Equal(t, map[int]string{7191: "known-id", 7192: "late-id"}[channel], replica.UpstreamAssetID)
		syncReplica(context.Background(), "deleting", replica)
		require.NoError(t, db.First(replica, replica.ID).Error)
		require.NoError(t, db.First(&source, source.ID).Error)
		if step < 2 {
			assert.Equal(t, model.AssetReplicaStatusDeleting, replica.Status, "500/403 must not be mistaken for NotFound")
			assert.NotEmpty(t, replica.UpstreamAssetID)
			assert.Greater(t, replica.NextSyncAt, now)
			now = replica.NextSyncAt
			if step == 1 {
				var config model.AssetChannelConfig
				require.NoError(t, db.Where("channel_id = ?", channel).First(&config).Error)
				require.Positive(t, config.AuthRejectedAt, "the 403 must pause deletion before a retry")
				// Simulate a configuration correction before the scheduled retry.
				require.NoError(t, db.Model(&config).Update("updated_at", config.AuthRejectedAt+1).Error)
			}
		} else {
			assert.Equal(t, model.AssetReplicaStatusDeleted, replica.Status)
		}
		expectedSource := model.StorageObjectStatusUploaded
		if step == 3 {
			expectedSource = model.StorageObjectStatusDeletePending
		}
		assert.Equal(t, expectedSource, source.Status, "source cleanup must wait for every channel")
	}
	claimed, err := model.ClaimAssetReplica(&replicas[1], now, now+120, "stale-candidate")
	require.NoError(t, err)
	assert.False(t, claimed, "a prefetched candidate must not overwrite completed deletion")
}

func TestDeleteReplicaAtProgress100UsesBackoffOnFailure(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"code":"InternalError","message":"temporary failure"}}`)
	}))
	t.Cleanup(upstream.Close)
	seedSyncChannel(t, 7199, 1000000, model.AssetChannelProtocolYoufangREST, upstream.URL)
	source := model.StorageObject{ObjectID: "del-backoff-obj", Purpose: model.StorageObjectPurposeAssetLibrary, Status: model.StorageObjectStatusUploaded}
	require.NoError(t, db.Create(&source).Error)
	asset := model.MediaAsset{PublicID: "del-backoff-asset", OwnerUserID: 42, StorageObjectID: source.ID, Status: model.AssetStatusReady}
	require.NoError(t, db.Create(&asset).Error)
	replica := model.AssetReplica{AssetID: asset.ID, ChannelID: 7199, Operation: model.AssetReplicaOperationSync, Status: model.AssetReplicaStatusActive, Progress: 100, UpstreamAssetID: "up-100"}
	require.NoError(t, db.Create(&replica).Error)
	require.NoError(t, DeleteAsset(asset.PublicID, 42, false, 0))

	now := common.GetTimestamp()
	candidates, err := model.ListDueAssetReplicas(now, 7199, model.AssetReplicaWorkloadMaintenance, 5)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	claimed, err := model.ClaimAssetReplica(candidates[0], now, now+120, "delete-backoff-worker")
	require.NoError(t, err)
	require.True(t, claimed)

	syncReplica(context.Background(), "delete-backoff-worker", candidates[0])
	require.NoError(t, db.First(&replica, replica.ID).Error)
	assert.Equal(t, model.AssetReplicaStatusDeleting, replica.Status)
	assert.Equal(t, 1, replica.Attempts)
	assert.GreaterOrEqual(t, replica.NextSyncAt, now+60, "failed deletion at progress 100 must back off at least 1 minute")
}

func TestDeleteAuthFailureSurvivesRestartAndKeepsOtherAccountsWorking(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	t.Setenv("STORAGE_CREDENTIAL_ENCRYPTION_KEY", "delete-guard-fixture")
	var denied, healthy atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		if r.URL.Path == "/api/v1/assets/healthy" {
			healthy.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		denied.Add(1)
		http.Error(w, "revoked", http.StatusUnauthorized)
	}))
	defer server.Close()
	f := newClearFixture(t, db, 7)
	var blocked model.AssetLibraryConnection
	for _, name := range []string{"revoked", "other"} {
		credential, err := encryptChannelCredential("fixture-" + name)
		require.NoError(t, err)
		library := model.AssetLibraryConnection{Name: name, Enabled: true, QPM: 1000000, BaseURL: server.URL, Protocol: model.AssetChannelProtocolYoufangREST, AuthType: model.AssetChannelAuthBearer, EncryptedCredential: credential}
		require.NoError(t, db.Create(&library).Error)
		ids := []string{"healthy"}
		if name == "revoked" {
			blocked = library
			ids = []string{"old-a", "old-b"}
		}
		for _, id := range ids {
			asset := f.asset(id, model.AssetStatusReady)
			f.copy(asset, &library, model.AssetReplica{Status: model.AssetReplicaStatusActive, UpstreamAssetID: id, Progress: 100})
			require.NoError(t, DeleteAsset(asset.PublicID, 7, false, 0))
		}
	}
	runSyncPass("batch")
	require.EqualValues(t, 1, denied.Load())
	assert.EqualValues(t, 1, healthy.Load())
	require.NoError(t, db.First(&blocked, blocked.ID).Error)
	require.Positive(t, blocked.AuthRejectedAt)
	require.NoError(t, db.Model(&model.AssetReplica{}).Where("library_id = ?", blocked.ID).Update("next_sync_at", 0).Error)
	runSyncPass("new-leader")
	assert.EqualValues(t, 1, denied.Load(), "a fresh dispatcher must still skip every copy on the rejected account")
	var pending int64
	require.NoError(t, db.Model(&model.AssetReplica{}).Where("library_id = ? AND status = ?", blocked.ID, model.AssetReplicaStatusDeleting).Count(&pending).Error)
	assert.EqualValues(t, 2, pending, "wait for credential recovery before giving up")
	require.NoError(t, db.Model(&blocked).UpdateColumn("auth_rejected_at", common.GetTimestamp()-86401).Error)
	runSyncPass("expired")
	assert.EqualValues(t, 1, denied.Load())
	var closed []model.AssetReplica
	require.NoError(t, db.Where("library_id = ?", blocked.ID).Find(&closed).Error)
	require.Len(t, closed, 2)
	for _, copy := range closed {
		assert.Equal(t, model.AssetReplicaStatusDeleted, copy.Status)
		assert.Contains(t, copy.LastError, "unconfirmed")
		assert.Zero(t, copy.NextSyncAt)
	}
}

func TestAssetRemovalProtectsLiveReferenceAndResumesAfterSuccessfulCredentialTest(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	t.Setenv("STORAGE_CREDENTIAL_ENCRYPTION_KEY", "shared-id-fixture")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "{}")
			return
		}
		assert.Equal(t, http.MethodDelete, r.Method)
		calls.Add(1)
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer server.Close()
	credential, err := encryptChannelCredential("fixture")
	require.NoError(t, err)
	library := model.AssetLibraryConnection{Name: "shared", Enabled: true, QPM: 1000000, BaseURL: server.URL, Protocol: model.AssetChannelProtocolYoufangREST, AuthType: model.AssetChannelAuthBearer, EncryptedCredential: credential, AuthRejectedAt: common.GetTimestamp()}
	require.NoError(t, db.Create(&library).Error)
	f := newClearFixture(t, db, 8)
	first := f.asset("first", model.AssetStatusReady)
	second := f.asset("second", model.AssetStatusReady)
	for _, asset := range []model.MediaAsset{first, second} {
		f.copy(asset, &library, model.AssetReplica{Status: model.AssetReplicaStatusActive, UpstreamAssetID: "shared", Progress: 100})
	}
	require.NoError(t, DeleteAsset(first.PublicID, 8, false, 0))
	require.NoError(t, TestLibraryConnection(context.Background(), library.ID, nil))
	runSyncPass("first-delete")
	assert.Zero(t, calls.Load(), "another asset still references the remote ID")
	var copy model.AssetReplica
	require.NoError(t, db.Where("asset_id = ?", first.ID).First(&copy).Error)
	require.Equal(t, model.AssetReplicaStatusDeleted, copy.Status)
	require.NoError(t, DeleteAsset(second.PublicID, 8, false, 0))
	runSyncPass("last-delete")
	runSyncPass("restarted")
	assert.EqualValues(t, 1, calls.Load(), "the last removal sends one DELETE even if the upstream returns 404")
	var last model.AssetReplica
	require.NoError(t, db.Where("asset_id = ?", second.ID).First(&last).Error)
	assert.Equal(t, model.AssetReplicaStatusDeleted, last.Status)
	assert.Empty(t, last.LastError)
	assert.Empty(t, last.UpstreamAssetID)
}

func TestMissingAssetDuringRemovalSkipsRedundantDelete(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	replica := seedSyncReplicas(t, 7422, model.AssetReplica{Status: model.AssetReplicaStatusActive, Progress: 100, UpstreamAssetID: "vanished"})[0]
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.NoError(t, db.Transaction(func(tx *gorm.DB) error { return model.RequestAssetDeletion(tx, replica.AssetID) }))
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer server.Close()
	seedSyncChannel(t, 7422, 1000000, model.AssetChannelProtocolYoufangREST, server.URL)
	runSyncPass("missing")
	runSyncPass("cleanup")
	require.NoError(t, db.First(&replica, replica.ID).Error)
	assert.Equal(t, model.AssetReplicaStatusDeleted, replica.Status)
	assert.EqualValues(t, 1, calls.Load())
}

func TestBatchRemovalSendsOneDeletePerUpstreamNamespace(t *testing.T) {
	db := setupAssetLibraryTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	f := newClearFixture(t, db, 9)
	t.Setenv("STORAGE_CREDENTIAL_ENCRYPTION_KEY", "batch-delete-fixture")
	for _, name := range []string{"original", "merged", "another"} {
		secret := "same-account"
		if name == "another" {
			secret = "different-account"
		}
		credential, err := encryptChannelCredential(secret)
		require.NoError(t, err)
		library := model.AssetLibraryConnection{Name: name, Enabled: true, QPM: 1000000, BaseURL: server.URL, Protocol: model.AssetChannelProtocolYoufangREST, AuthType: model.AssetChannelAuthBearer, EncryptedCredential: credential}
		require.NoError(t, db.Create(&library).Error)
		asset := f.asset(name, model.AssetStatusReady)
		f.copy(asset, &library, model.AssetReplica{Status: model.AssetReplicaStatusActive, UpstreamAssetID: "common-id", Progress: 100})
	}
	result, err := model.PurgeAssetGroup(f.group.ID, 9, 9)
	require.NoError(t, err)
	require.Equal(t, 3, result.DeletedAssetCount)
	runSyncPass("batch-removal")
	assert.EqualValues(t, 2, calls.Load(), "merged references share one delete, but the independent account needs its own")
	var remaining int64
	require.NoError(t, db.Model(&model.AssetReplica{}).Where("status <> ?", model.AssetReplicaStatusDeleted).Count(&remaining).Error)
	assert.Zero(t, remaining)
}
