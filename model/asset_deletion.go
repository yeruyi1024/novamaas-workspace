package model

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// File-lock waiters must see the previous holder's committed cleanup without
// locking sibling assets or replicas. SQLite keeps its default isolation.
func AssetDeletionTxOptions() *sql.TxOptions {
	if DB.Dialector.Name() == "sqlite" {
		return nil
	}
	return &sql.TxOptions{Isolation: sql.LevelReadCommitted}
}

func lockAssetReplica(tx *gorm.DB, id int64) (*MediaAsset, *AssetReplica, error) {
	var reference AssetReplica
	if err := tx.Select("asset_id").First(&reference, id).Error; err != nil {
		return nil, nil, err
	}
	var asset MediaAsset
	if err := lockForUpdate(tx).First(&asset, reference.AssetID).Error; err != nil {
		return nil, nil, err
	}
	var replica AssetReplica
	if err := lockForUpdate(tx).First(&replica, id).Error; err != nil {
		return nil, nil, err
	}
	return &asset, &replica, nil
}

func ownsAssetReplica(replica *AssetReplica, owner string) bool {
	return owner != "" && replica.LockedBy == owner &&
		(replica.Status == AssetReplicaStatusSyncing || replica.Status == AssetReplicaStatusActive)
}

func assetDeletionRequested(asset *MediaAsset, replica *AssetReplica) bool {
	return asset.Status == AssetStatusDeleted || replica.Operation == AssetReplicaOperationDelete
}

// assetReplicaDeletionUpdates starts (or restarts) a replica's deletion with a
// fresh retry budget; failures recorded later still increment attempts.
func assetReplicaDeletionUpdates(now int64) map[string]any {
	return map[string]any{
		"operation": AssetReplicaOperationDelete, "status": AssetReplicaStatusDeleting, "next_sync_at": now,
		"locked_by": "", "lease_until": 0, "attempts": 0, "updated_at": now,
	}
}

// The asset lock serializes this final check with late submission results.
func queueDeletedAssetStorage(tx *gorm.DB, asset *MediaAsset, now int64) error {
	if asset.Status != AssetStatusDeleted || asset.StorageObjectID <= 0 {
		return nil
	}
	var replicas []AssetReplica
	if err := lockForUpdate(tx).Select("status").Where("asset_id = ?", asset.ID).Find(&replicas).Error; err != nil {
		return err
	}
	for _, replica := range replicas {
		if replica.Status != AssetReplicaStatusDeleted {
			return nil
		}
	}
	// Copied assets share the file. The file row serializes this check with
	// copying and other final deletions. Reading the sharing assets without
	// locks avoids deadlocks; a stale snapshot can only show an asset as still
	// live, because a copy needs a live source and deletion is never undone.
	var object StorageObject
	if err := lockForUpdate(tx).Select("id").Where("id = ?", asset.StorageObjectID).Limit(1).Find(&object).Error; err != nil || object.ID == 0 {
		return err
	}
	var sharing []MediaAsset
	if err := tx.Select("id").Where("storage_object_id = ? AND id <> ? AND status <> ?", asset.StorageObjectID, asset.ID, AssetStatusDeleted).
		Limit(1).Find(&sharing).Error; err != nil {
		return err
	}
	if len(sharing) > 0 {
		return nil
	}
	// Other deleted assets may still be cleaning their upstream copies. Read
	// without sibling row locks so cleanup retains the existing lock order.
	var unfinished []AssetReplica
	sharedIDs := tx.Model(&MediaAsset{}).Select("id").Where("storage_object_id = ?", asset.StorageObjectID)
	if err := tx.Select("id").Where("asset_id IN (?) AND status <> ?", sharedIDs, AssetReplicaStatusDeleted).
		Limit(1).Find(&unfinished).Error; err != nil {
		return err
	}
	if len(unfinished) > 0 {
		return nil
	}
	return tx.Model(&StorageObject{}).Where("id = ? AND status NOT IN ?", asset.StorageObjectID,
		[]string{StorageObjectStatusDeletePending, StorageObjectStatusDeleting, StorageObjectStatusDeleted}).
		Updates(map[string]any{"status": StorageObjectStatusDeletePending, "delete_after": now, "last_error": "", "updated_at": now}).Error
}

// RequestAssetDeletion must run inside the caller's transaction. Live creation
// leases remain owned until their returned IDs are saved for upstream deletion.
func RequestAssetDeletion(tx *gorm.DB, assetID int64) error {
	var asset MediaAsset
	if err := lockForUpdate(tx).First(&asset, assetID).Error; err != nil {
		return err
	}
	return deleteLockedAsset(tx, &asset)
}

// RequestAssetDeletionIfStatusIn locks the asset row and deletes it only if it
// is still active and (when allowedStatuses is non-empty) its locked status
// matches allowedStatuses. Returns false when a concurrent sync or deletion
// moved the asset out of the filter before the lock was acquired.
func RequestAssetDeletionIfStatusIn(tx *gorm.DB, assetID int64, allowedStatuses []string) (bool, error) {
	var asset MediaAsset
	if err := lockForUpdate(tx).First(&asset, assetID).Error; err != nil {
		return false, err
	}
	if asset.Status == AssetStatusDeleted {
		return false, nil
	}
	if len(allowedStatuses) > 0 && !slices.Contains(allowedStatuses, asset.Status) {
		return false, nil
	}
	return true, deleteLockedAsset(tx, &asset)
}

func deleteLockedAsset(tx *gorm.DB, asset *MediaAsset) error {
	now := common.GetTimestamp()
	if err := tx.Model(asset).Updates(map[string]any{"status": AssetStatusDeleted, "deleted_slot": asset.ID, "updated_at": now}).Error; err != nil {
		return err
	}
	asset.Status = AssetStatusDeleted
	asset.DeletedSlot = asset.ID
	var replicas []AssetReplica
	if err := lockForUpdate(tx).Where("asset_id = ?", asset.ID).Order("id asc").Find(&replicas).Error; err != nil {
		return err
	}
	for index := range replicas {
		replica := &replicas[index]
		updates := assetReplicaDeletionUpdates(now)
		if replica.LockedBy != "" && replica.LeaseUntil > now && ownsAssetReplica(replica, replica.LockedBy) {
			delete(updates, "status")
			delete(updates, "locked_by")
			delete(updates, "lease_until")
		} else if replica.Status == AssetReplicaStatusDeleted || replica.UpstreamAssetID == "" {
			updates["status"], updates["next_sync_at"], updates["progress"] = AssetReplicaStatusDeleted, 0, 100
		}
		updates["last_error"] = ""
		if err := tx.Model(replica).Updates(updates).Error; err != nil {
			return err
		}
	}
	return queueDeletedAssetStorage(tx, asset, now)
}

// ErrAssetOwnerOutranksOperator rejects clearing assets of an owner whose role
// is not below the operator's. Bulk cleanup across owners skips those assets;
// any other permission failure (an operator no longer an enabled
// administrator) still stops it.
var ErrAssetOwnerOutranksOperator = fmt.Errorf("%w: the asset owner has an equal or higher role", ErrAssetCopyPermissionDenied)

type UserAssetPurgeResult struct {
	OwnerUserID       int `json:"owner_user_id"`
	DeletedAssetCount int `json:"deleted_asset_count"`
	DeletedGroupCount int `json:"deleted_group_count"`
}

const assetPurgeBatchSize = 100

// CheckUserAssetPurgePermission verifies that operatorID may purge assets owned
// by targetUserID (self is always allowed; otherwise operator must be an
// enabled admin strictly outranking target, or root). A deleted owner keeps its
// role for this check; an owner removed outright leaves assets any such admin
// may clear.
func CheckUserAssetPurgePermission(tx *gorm.DB, targetUserID, operatorID int) error {
	if targetUserID == operatorID && operatorID > 0 {
		return nil
	}
	if tx == nil {
		tx = DB
	}
	return checkUserAssetPurgePermission(tx, targetUserID, operatorID)
}

func checkUserAssetPurgePermission(tx *gorm.DB, targetUserID, operatorID int) error {
	// Users deleted before deletion purged their assets (or whose purge failed)
	// still own unusable assets that admins must be able to clear.
	var users []User
	if err := tx.Unscoped().Select("id", "status", "role", "deleted_at").Where("id IN ?", []int{targetUserID, operatorID}).Find(&users).Error; err != nil {
		return err
	}
	var operator, target User
	for _, user := range users {
		if user.Id == operatorID {
			operator = user
		}
		if user.Id == targetUserID {
			target = user
		}
	}
	if operator.Id == 0 || operator.DeletedAt.Valid || operator.Status != common.UserStatusEnabled || operator.Role < common.RoleAdminUser {
		return ErrAssetCopyPermissionDenied
	}
	if target.Id != 0 && operator.Role != common.RoleRootUser && operator.Role <= target.Role {
		return ErrAssetOwnerOutranksOperator
	}
	return nil
}

// assetPurgeScope selects whose assets are purged: every group of an owner, or
// one group of that owner when GroupID is set.
type assetPurgeScope struct {
	OwnerUserID int
	GroupID     int64
}

// purgeAssetsInBatches clears the scope's active assets in bounded short
// transactions (100 assets per batch) followed by one bulk update for empty
// groups. On partial failure it returns the already-committed counts alongside
// the error so callers can still record an accurate audit log.
func purgeAssetsInBatches(scope assetPurgeScope, beforeBatch func(tx *gorm.DB) error) (*UserAssetPurgeResult, error) {
	ownerUserID := scope.OwnerUserID
	result := &UserAssetPurgeResult{OwnerUserID: ownerUserID}
	if ownerUserID <= 0 {
		return result, nil
	}
	if DB.Migrator().HasTable(&MediaAsset{}) {
		for {
			batchDeleted := 0
			err := DB.Transaction(func(tx *gorm.DB) error {
				if beforeBatch != nil {
					if err := beforeBatch(tx); err != nil {
						return err
					}
				}
				query := lockForUpdate(tx).Select("id").
					Where("owner_user_id = ? AND status <> ?", ownerUserID, AssetStatusDeleted)
				if scope.GroupID > 0 {
					query = query.Where("group_id = ?", scope.GroupID)
				}
				var assets []MediaAsset
				if err := query.Order("id asc").Limit(assetPurgeBatchSize).Find(&assets).Error; err != nil {
					return err
				}
				for _, asset := range assets {
					if err := RequestAssetDeletion(tx, asset.ID); err != nil {
						return err
					}
				}
				batchDeleted = len(assets)
				return nil
			}, AssetDeletionTxOptions())
			if err != nil {
				return result, err
			}
			result.DeletedAssetCount += batchDeleted
			if batchDeleted < assetPurgeBatchSize {
				break
			}
		}
	}
	if DB.Migrator().HasTable(&AssetGroup{}) {
		err := DB.Transaction(func(tx *gorm.DB) error {
			if beforeBatch != nil {
				if err := beforeBatch(tx); err != nil {
					return err
				}
			}
			query := lockForUpdate(tx).Select("id").
				Where("owner_user_id = ? AND status <> ?", ownerUserID, AssetStatusDeleted)
			if scope.GroupID > 0 {
				query = query.Where("id = ?", scope.GroupID)
			}
			var groups []AssetGroup
			if err := query.Order("id asc").Find(&groups).Error; err != nil {
				return err
			}
			if len(groups) == 0 {
				return nil
			}
			groupIDs := make([]int64, 0, len(groups))
			for _, group := range groups {
				groupIDs = append(groupIDs, group.ID)
			}
			// Keep any group that received a concurrent upload while assets were being purged.
			var nonEmptyGroupIDs []int64
			if tx.Migrator().HasTable(&MediaAsset{}) {
				if err := tx.Model(&MediaAsset{}).Distinct("group_id").
					Where("group_id IN ? AND status <> ?", groupIDs, AssetStatusDeleted).
					Pluck("group_id", &nonEmptyGroupIDs).Error; err != nil {
					return err
				}
			}
			nonEmpty := make(map[int64]bool, len(nonEmptyGroupIDs))
			for _, id := range nonEmptyGroupIDs {
				nonEmpty[id] = true
			}
			emptyGroupIDs := make([]int64, 0, len(groupIDs))
			for _, id := range groupIDs {
				if !nonEmpty[id] {
					emptyGroupIDs = append(emptyGroupIDs, id)
				}
			}
			if len(emptyGroupIDs) == 0 {
				return nil
			}
			now := common.GetTimestamp()
			if err := tx.Model(&AssetGroup{}).Where("id IN ?", emptyGroupIDs).Updates(map[string]any{
				"status":       AssetStatusDeleted,
				"deleted_slot": gorm.Expr("id"),
				"updated_at":   now,
			}).Error; err != nil {
				return err
			}
			result.DeletedGroupCount = len(emptyGroupIDs)
			return nil
		}, AssetDeletionTxOptions())
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

// PurgeUserAssets clears all active asset groups and assets owned by targetUserID
// in short bounded transactions (100 assets per batch) to avoid long locks on
// large accounts, while keeping the account, AK/SK keys, and webhook settings intact.
func PurgeUserAssets(targetUserID, operatorID int) (*UserAssetPurgeResult, error) {
	if targetUserID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	if err := checkUserAssetPurgePermission(DB, targetUserID, operatorID); err != nil {
		return nil, err
	}
	return purgeAssetsInBatches(assetPurgeScope{OwnerUserID: targetUserID}, func(tx *gorm.DB) error {
		return checkUserAssetPurgePermission(tx, targetUserID, operatorID)
	})
}

// PurgeAssetGroup deletes every active asset in one group and then the group
// itself. When operatorID differs from ownerUserID, the operator must satisfy
// the same role hierarchy check as PurgeUserAssets. A group that receives a
// concurrent upload is kept, which the result reports with DeletedGroupCount == 0.
func PurgeAssetGroup(groupID int64, ownerUserID, operatorID int) (*UserAssetPurgeResult, error) {
	if groupID <= 0 || ownerUserID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var beforeBatch func(tx *gorm.DB) error
	if operatorID != ownerUserID {
		if err := checkUserAssetPurgePermission(DB, ownerUserID, operatorID); err != nil {
			return nil, err
		}
		beforeBatch = func(tx *gorm.DB) error {
			return checkUserAssetPurgePermission(tx, ownerUserID, operatorID)
		}
	}
	return purgeAssetsInBatches(assetPurgeScope{OwnerUserID: ownerUserID, GroupID: groupID}, beforeBatch)
}

func CanSubmitAssetReplica(id int64, owner string) (allowed bool, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		asset, replica, err := lockAssetReplica(tx, id)
		if err != nil {
			return err
		}
		allowed = ownsAssetReplica(replica, owner) && replica.LeaseUntil > common.GetTimestamp() &&
			replica.Status == AssetReplicaStatusSyncing && replica.UpstreamAssetID == "" &&
			!assetDeletionRequested(asset, replica) &&
			(asset.Status == AssetStatusProcessing || asset.Status == AssetStatusReady)
		return nil
	})
	return allowed, err
}

// FinishAssetReplicaSubmission preserves a returned ID when deletion overtakes
// an in-flight submission; the original lease stays owned until this point.
func FinishAssetReplicaSubmission(id int64, owner string, upstreamID string, nextSyncAt int64) error {
	if upstreamID == "" {
		return errors.New("upstream asset ID is required")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		asset, replica, err := lockAssetReplica(tx, id)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		owned := ownsAssetReplica(replica, owner)
		if owned && !assetDeletionRequested(asset, replica) {
			return tx.Model(replica).Updates(map[string]any{
				"status": AssetReplicaStatusProcessing, "progress": 50, "upstream_asset_id": upstreamID,
				"next_sync_at": nextSyncAt, "locked_by": "", "lease_until": 0,
				"last_error": "", "last_synced_at": now, "updated_at": now,
			}).Error
		}
		if !assetDeletionRequested(asset, replica) {
			return errors.New("asset submission lease was lost before its returned ID could be saved")
		}
		updates := assetReplicaDeletionUpdates(now)
		updates["upstream_asset_id"] = upstreamID
		if replica.LockedBy != "" && replica.LockedBy != owner && replica.LeaseUntil > now {
			delete(updates, "status")
			delete(updates, "locked_by")
			delete(updates, "lease_until")
		}
		return tx.Model(replica).Updates(updates).Error
	})
}

// AcknowledgeAssetReplicaDeletion checks the current ID before final cleanup.
func AcknowledgeAssetReplicaDeletion(id int64, owner, upstreamID string) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		asset, replica, err := lockAssetReplica(tx, id)
		if err != nil {
			return err
		}
		if !ownsAssetReplica(replica, owner) || !assetDeletionRequested(asset, replica) {
			return errors.New("asset replica deletion lease was lost")
		}
		now := common.GetTimestamp()
		updates := assetReplicaDeletionUpdates(now)
		updates["last_error"] = ""
		if upstreamID != "" {
			updates["last_synced_at"] = now
		}
		// If a late ID replaced the one just deleted, release the lease and
		// delete that ID next. Never clear it with the older HTTP response.
		if replica.UpstreamAssetID == "" || replica.UpstreamAssetID == upstreamID {
			updates["status"], updates["next_sync_at"], updates["progress"] = AssetReplicaStatusDeleted, 0, 100
		}
		if err := tx.Model(replica).Updates(updates).Error; err != nil {
			return err
		}
		if err := failAssetIfNoCopyCanFinish(tx, asset, now); err != nil {
			return err
		}
		return queueDeletedAssetStorage(tx, asset, now)
	}, AssetDeletionTxOptions())
}

// UploadingAssetLibraries returns the accounts that can upload: enabled and
// linked to an existing, enabled channel.
func UploadingAssetLibraries(tx *gorm.DB) (map[int]bool, error) {
	var linked []int
	if err := tx.Model(&AssetChannelConfig{}).Where("library_id > ? AND enabled = ? AND channel_id IN (?)", 0, true, tx.Model(&Channel{}).Select("id")).
		Distinct().Pluck("library_id", &linked).Error; err != nil {
		return nil, err
	}
	uploading := make(map[int]bool, len(linked))
	if len(linked) == 0 {
		return uploading, nil
	}
	var enabled []int
	if err := tx.Model(&AssetLibraryConnection{}).Where("id IN ? AND enabled = ?", linked, true).Pluck("id", &enabled).Error; err != nil {
		return nil, err
	}
	for _, id := range enabled {
		uploading[id] = true
	}
	return uploading, nil
}

// failedFinally reports a copy that will not be retried: rejected by review,
// or failed with no retry scheduled.
func (replica *AssetReplica) failedFinally() bool {
	return replica.Status == AssetReplicaStatusRejected || (replica.Status == AssetReplicaStatusFailed && replica.NextSyncAt == 0)
}

// ReplicaFailureClearOutcome reports what ClearAssetReplicaFailure did.
type ReplicaFailureClearOutcome int

const (
	// ReplicaFailureNotCleared: the copy was gone, busy, or not a failure.
	ReplicaFailureNotCleared ReplicaFailureClearOutcome = iota
	// ReplicaFailureDropped: only this account's copy was removed.
	ReplicaFailureDropped
	// ReplicaFailureAssetDeleted: the unusable asset was deleted.
	ReplicaFailureAssetDeleted
	// ReplicaFailureKept: a failure left in place because the asset is still
	// synchronizing on a working account, or its owner outranks the operator.
	ReplicaFailureKept
)

// ClearAssetReplicaFailure settles one account's failed copy under the asset's
// lock; uploading is UploadingAssetLibraries' result. On an account that cannot
// upload, a paused, unfinished copy counts as failed too. The asset is deleted
// when no other copy may still succeed. A copy still synchronizing on a working
// account keeps the failure in place until that copy settles. When the only
// copies left are paused on accounts that cannot upload, just this copy is
// dropped: the asset keeps waiting for those accounts, and clearing them later
// settles it. A dropped copy is uploaded anew when this account is filled again.
func ClearAssetReplicaFailure(replicaID int64, operatorID int, uploading map[int]bool) (outcome ReplicaFailureClearOutcome, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		outcome = ReplicaFailureNotCleared
		asset, target, err := lockAssetReplica(tx, replicaID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil // removed meanwhile: nothing left to clear
		}
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if target.LibraryID == nil || target.Operation != AssetReplicaOperationSync || (target.LockedBy != "" && target.LeaseUntil > now) {
			return nil
		}
		paused := !uploading[*target.LibraryID]
		unfinished := target.Status != AssetReplicaStatusActive && target.Status != AssetReplicaStatusDeleted && target.Status != AssetReplicaStatusDeleting
		if !target.failedFinally() && !(paused && unfinished) {
			return nil
		}
		var copies []AssetReplica
		if err := lockForUpdate(tx).Where("asset_id = ? AND id <> ?", asset.ID, target.ID).Order("id asc").Find(&copies).Error; err != nil {
			return err
		}
		liveElsewhere, pausedElsewhere := false, false
		for _, other := range copies {
			final := other.Operation == AssetReplicaOperationDelete || other.Status == AssetReplicaStatusDeleted ||
				other.Status == AssetReplicaStatusDeleting || other.failedFinally()
			switch {
			case final:
			case other.Status == AssetReplicaStatusActive || other.LibraryID == nil || uploading[*other.LibraryID]:
				liveElsewhere = true
			default:
				pausedElsewhere = true
			}
		}
		mayStillSucceed := liveElsewhere || (pausedElsewhere && !paused)
		unusable := asset.Status == AssetStatusUnavailable ||
			((asset.Status == AssetStatusSyncFailed || asset.Status == AssetStatusProcessing) && !mayStillSucceed)
		if asset.Status == AssetStatusReady || (!unusable && (paused || !liveElsewhere)) {
			updates := assetReplicaDeletionUpdates(now)
			if target.UpstreamAssetID == "" {
				updates["status"], updates["next_sync_at"], updates["progress"] = AssetReplicaStatusDeleted, 0, 100
			}
			updates["last_error"] = ""
			outcome = ReplicaFailureDropped
			return tx.Model(target).Updates(updates).Error
		}
		if !unusable {
			outcome = ReplicaFailureKept
			return nil
		}
		if err := CheckUserAssetPurgePermission(tx, asset.OwnerUserID, operatorID); errors.Is(err, ErrAssetOwnerOutranksOperator) {
			outcome = ReplicaFailureKept
			return nil
		} else if err != nil {
			return err
		}
		outcome = ReplicaFailureAssetDeleted
		return deleteLockedAsset(tx, asset)
	}, AssetDeletionTxOptions())
	return outcome, err
}

func RetryAssetReplicaSynchronization(id int64) (retried bool, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		asset, replica, err := lockAssetReplica(tx, id)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if assetDeletionRequested(asset, replica) || replica.Status != AssetReplicaStatusFailed ||
			(replica.LockedBy != "" && replica.LeaseUntil > now) || asset.Status == AssetStatusUnavailable {
			return nil
		}
		status, progress := AssetReplicaStatusPending, 0
		if replica.UpstreamAssetID != "" {
			status, progress = AssetReplicaStatusProcessing, 50
		}
		if err := tx.Model(replica).Updates(map[string]any{"status": status, "progress": progress, "created_at": now,
			"attempts": 0, "last_error": "", "next_sync_at": now, "locked_by": "", "lease_until": 0, "updated_at": now}).Error; err != nil {
			return err
		}
		if asset.Status == AssetStatusSyncFailed {
			if err := tx.Model(asset).Updates(map[string]any{"status": AssetStatusProcessing, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		retried = true
		return nil
	})
	return retried, err
}
