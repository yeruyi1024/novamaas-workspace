package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// AssetLibraryConnection identifies one upstream resource namespace. Multiple
// routing channels can share its credentials, replicas and request budget.
type AssetLibraryConnection struct {
	ID                   int     `json:"id" gorm:"primaryKey"`
	Name                 string  `json:"name" gorm:"type:varchar(128)"`
	ProviderName         string  `json:"provider_name" gorm:"type:varchar(128)"`
	Enabled              bool    `json:"enabled"`
	Protocol             string  `json:"protocol" gorm:"type:varchar(32)"`
	AuthType             string  `json:"auth_type" gorm:"type:varchar(16)"`
	BaseURL              string  `json:"base_url" gorm:"type:varchar(1024)"`
	Region               string  `json:"region" gorm:"type:varchar(64)"`
	Service              string  `json:"service" gorm:"type:varchar(64)"`
	APIVersion           string  `json:"api_version" gorm:"type:varchar(32)"`
	ProjectName          string  `json:"project_name" gorm:"type:varchar(128)"`
	QPM                  int     `json:"qpm"`
	AccessKeyID          string  `json:"-" gorm:"type:varchar(255)"`
	AccessKeyHint        string  `json:"access_key_hint" gorm:"type:varchar(16)"`
	EncryptedCredential  string  `json:"-" gorm:"type:text"`
	CredentialKeyVersion string  `json:"-" gorm:"type:varchar(32)"`
	LegacyChannelID      *int    `json:"legacy_channel_id,omitempty" gorm:"uniqueIndex"`
	ResourceKey          *string `json:"-" gorm:"type:char(64);uniqueIndex"`
	RateLimitLibraryID   int     `json:"-"`
	DeleteRequestedAt    int64   `json:"delete_requested_at,omitempty" gorm:"bigint"`
	CreatedAt            int64   `json:"created_at" gorm:"bigint;index"`
	UpdatedAt            int64   `json:"updated_at" gorm:"bigint;index"`
}

func (value *AssetLibraryConnection) BeforeCreate(_ *gorm.DB) error {
	setAssetTimestamps(&value.CreatedAt, &value.UpdatedAt)
	return nil
}

func LockAssetLibraryConnection(tx *gorm.DB, libraryID int) (*AssetLibraryConnection, error) {
	var library AssetLibraryConnection
	if err := lockForUpdate(tx).First(&library, libraryID).Error; err != nil {
		return nil, err
	}
	return &library, nil
}

// LockAssetLibraryChannels serializes ownership changes even when a channel has
// no binding row yet. Read only the public fields required for association.
func LockAssetLibraryChannels(tx *gorm.DB, channelIDs []int) ([]Channel, error) {
	var channels []Channel
	err := lockForUpdate(tx).Select("id", "type", "name").Where("id IN ?", channelIDs).Order("id asc").Find(&channels).Error
	return channels, err
}

func (value AssetLibraryConnection) ProviderConfig(channelID int) AssetChannelConfig {
	return AssetChannelConfig{
		ChannelID: channelID, LibraryID: value.ID, RateLimitLibraryID: value.RateLimitLibraryID, DeleteRequestedAt: value.DeleteRequestedAt, Enabled: value.Enabled,
		Protocol: value.Protocol, AuthType: value.AuthType, BaseURL: value.BaseURL,
		Region: value.Region, Service: value.Service, APIVersion: value.APIVersion,
		ProjectName: value.ProjectName, QPM: value.QPM, AccessKeyID: value.AccessKeyID,
		AccessKeyHint: value.AccessKeyHint, EncryptedCredential: value.EncryptedCredential,
		CredentialKeyVersion: value.CredentialKeyVersion,
		CreatedAt:            value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func AssetLibraryFromConfig(name string, config AssetChannelConfig) AssetLibraryConnection {
	return AssetLibraryConnection{
		Name: name, ProviderName: name, Enabled: config.Enabled, Protocol: config.Protocol, AuthType: config.AuthType,
		BaseURL: config.BaseURL, Region: config.Region, Service: config.Service,
		APIVersion: config.APIVersion, ProjectName: config.ProjectName, QPM: config.QPM,
		AccessKeyID: config.AccessKeyID, AccessKeyHint: config.AccessKeyHint,
		EncryptedCredential: config.EncryptedCredential, CredentialKeyVersion: config.CredentialKeyVersion,
		CreatedAt: config.CreatedAt, UpdatedAt: config.UpdatedAt,
	}
}

// RateLimitID separates shared-library budgets from legacy channel budgets.
// These keys are internal rate-limiter buckets, never routing-channel IDs.
func (value AssetChannelConfig) RateLimitID() int {
	if value.RateLimitLibraryID > 0 {
		return -value.RateLimitLibraryID
	}
	if value.LibraryID > 0 {
		return -value.LibraryID
	}
	return value.ChannelID
}

// MigrateAssetLibraryConnections only rehomes local metadata. It neither
// contacts upstream providers nor merges, reuploads or deletes old replicas.
func MigrateAssetLibraryConnections(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var configs []AssetChannelConfig
		if err := lockForUpdate(tx).Where("(library_id = ? OR library_id IS NULL) AND (protocol <> ? OR encrypted_credential <> ?)", 0, "", "").Order("channel_id asc").Find(&configs).Error; err != nil {
			return err
		}
		for _, config := range configs {
			if config.ChannelID <= 0 {
				return errors.New("legacy asset configuration has an invalid channel ID")
			}
			var library AssetLibraryConnection
			err := tx.Where("legacy_channel_id = ?", config.ChannelID).First(&library).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				name := fmt.Sprintf("Asset library #%d", config.ChannelID)
				var channel Channel
				if result := tx.Select("id", "name").Where("id = ?", config.ChannelID).Find(&channel); result.Error != nil {
					return result.Error
				} else if channel.Name != "" {
					name = channel.Name
				}
				library = AssetLibraryFromConfig(name, config)
				library.LegacyChannelID = new(int)
				*library.LegacyChannelID = config.ChannelID
				if err := tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(logger.Silent)}).Create(&library).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if err := tx.Model(&config).Update("library_id", library.ID).Error; err != nil {
				return err
			}
			for _, replicaModel := range []any{&AssetReplica{}, &AssetGroupReplica{}} {
				if err := tx.Model(replicaModel).Where("channel_id = ? AND library_id IS NULL", config.ChannelID).
					Update("library_id", library.ID).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// MergeAssetLibraryGroup folds accounts that point at exactly the same upstream
// account into the one holding the most active copies (lowest ID on a tie).
// Channel bindings move to it and it takes the name of the lowest-ID account.
// Active copies fill gaps or replace unfinished/failed copies, which move to
// the old account instead. Nothing is uploaded again and nothing
// upstream is deleted; surplus copies stay with their old account, which keeps
// its credentials so those copies can still be removed with the asset; an old
// account holding no copies at all is deleted. It
// returns 0, changing nothing, while any of the accounts has a request in
// flight, so a later run retries; otherwise it returns the kept account's ID.
func MergeAssetLibraryGroup(ids []int, resourceKey string) (int, error) {
	keptID := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var libraries []AssetLibraryConnection
		if err := lockForUpdate(tx).Where("id IN ?", ids).Order("id asc").Find(&libraries).Error; err != nil {
			return err
		}
		for _, library := range libraries {
			if library.DeleteRequestedAt > 0 {
				return nil
			}
		}
		now := common.GetTimestamp()
		var inFlight int64
		if err := tx.Model(&AssetReplica{}).Where("library_id IN ? AND locked_by <> ? AND lease_until > ?", ids, "", now).Count(&inFlight).Error; err != nil {
			return err
		}
		if inFlight > 0 || len(libraries) < 2 {
			return nil
		}
		var counts []struct {
			LibraryID int
			Count     int64
		}
		if err := tx.Model(&AssetReplica{}).Where("library_id IN ? AND status = ? AND operation = ?", ids, AssetReplicaStatusActive, AssetReplicaOperationSync).
			Select("library_id, count(*) as count").Group("library_id").Find(&counts).Error; err != nil {
			return err
		}
		usable := make(map[int]int64, len(counts))
		for _, count := range counts {
			usable[count.LibraryID] = count.Count
		}
		keep, enabled, qpm := libraries[0], false, 0
		for _, library := range libraries {
			if usable[library.ID] > usable[keep.ID] {
				keep = library
			}
			enabled = enabled || library.Enabled
			if library.QPM > 0 && (qpm == 0 || library.QPM < qpm) {
				qpm = library.QPM
			}
		}
		var others []int
		for _, library := range libraries {
			if library.ID != keep.ID {
				others = append(others, library.ID)
			}
		}
		if err := tx.Model(&AssetChannelConfig{}).Where("library_id IN ?", others).Updates(map[string]any{"library_id": keep.ID, "updated_at": now}).Error; err != nil {
			return err
		}
		for _, table := range []struct {
			model  any
			column string
		}{{&AssetReplica{}, "asset_id"}, {&AssetGroupReplica{}, "group_id"}} {
			isAsset := table.column == "asset_id"
			var held []struct {
				ID        int64
				Owner     int64
				Status    string
				Operation string
			}
			columns := "id, " + table.column + " as owner, status"
			if isAsset {
				columns += ", operation"
			}
			if err := tx.Model(table.model).Where("library_id = ?", keep.ID).Select(columns).Find(&held).Error; err != nil {
				return err
			}
			taken := make(map[int64]int, len(held))
			for index, copy := range held {
				taken[copy.Owner] = index
			}
			var candidates []struct {
				ID        int64
				Owner     int64
				LibraryID int
			}
			query := tx.Model(table.model).Where("library_id IN ? AND status = ?", others, AssetReplicaStatusActive).Order("id asc").Select("id, library_id, " + table.column + " as owner")
			if isAsset {
				query = query.Where("operation = ?", AssetReplicaOperationSync)
			}
			if err := query.Find(&candidates).Error; err != nil {
				return err
			}
			var moving []int64
			for _, candidate := range candidates {
				if index, exists := taken[candidate.Owner]; exists {
					if index < 0 {
						continue
					}
					copy := held[index]
					if isAsset && copy.Operation != AssetReplicaOperationSync {
						continue
					}
					switch copy.Status {
					case AssetReplicaStatusPending, AssetReplicaStatusSyncing, AssetReplicaStatusProcessing, AssetReplicaStatusFailed:
						// Swap ownership inside this transaction to retain both rows
						// without colliding with the (asset/group, library) index.
						if err := tx.Model(table.model).Where("id = ?", candidate.ID).Update("library_id", nil).Error; err != nil {
							return err
						}
						if err := tx.Model(table.model).Where("id = ?", copy.ID).Update("library_id", candidate.LibraryID).Error; err != nil {
							return err
						}
					default:
						continue // preserve active copies, rejection and deletion intent
					}
				}
				taken[candidate.Owner] = -1
				moving = append(moving, candidate.ID)
			}
			for start := 0; start < len(moving); start += 500 {
				end := min(start+500, len(moving))
				if err := tx.Model(table.model).Where("id IN ?", moving[start:end]).Update("library_id", keep.ID).Error; err != nil {
					return err
				}
			}
		}
		// Retired accounts keep their credentials and copies, but all their
		// maintenance requests must spend the surviving account's budget.
		if err := tx.Model(&AssetLibraryConnection{}).Where("id IN ? OR rate_limit_library_id IN ?", ids, ids).
			Update("rate_limit_library_id", keep.ID).Error; err != nil {
			return err
		}
		// An account left with no copies and no channels has nothing to keep.
		for _, id := range others {
			var held int64
			if err := tx.Model(&AssetReplica{}).Where("library_id = ?", id).Count(&held).Error; err != nil {
				return err
			}
			if held == 0 {
				if err := tx.Model(&AssetGroupReplica{}).Where("library_id = ?", id).Count(&held).Error; err != nil {
					return err
				}
			}
			if held == 0 {
				if err := tx.Delete(&AssetLibraryConnection{}, id).Error; err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&AssetLibraryConnection{}).Where("resource_key = ? AND id <> ?", resourceKey, keep.ID).Update("resource_key", nil).Error; err != nil {
			return err
		}
		keptID = keep.ID
		// The merged account is titled after the lowest-ID account of the group,
		// which for migrated accounts is the channel with the smallest ID.
		return tx.Model(&AssetLibraryConnection{}).Where("id = ?", keep.ID).
			Updates(map[string]any{"resource_key": resourceKey, "enabled": enabled, "qpm": qpm, "name": libraries[0].Name, "provider_name": libraries[0].ProviderName, "updated_at": now}).Error
	})
	return keptID, err
}

var ErrAssetLibraryLinked = errors.New("unlink all channels before deleting this resource account")
var ErrAssetLibraryBudgetInUse = errors.New("delete historical accounts sharing this account's request budget first")

// RequestAssetLibraryDeletion queues this account's copies only. Platform
// assets stay live, and in-flight submissions retain their leases and late IDs.
func RequestAssetLibraryDeletion(libraryID int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		library, err := LockAssetLibraryConnection(tx, libraryID)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&AssetChannelConfig{}).Where("library_id = ? AND channel_id IN (?)", libraryID, tx.Model(&Channel{}).Select("id")).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAssetLibraryLinked
		}
		if err := tx.Model(&AssetLibraryConnection{}).Where("rate_limit_library_id = ? AND id <> ?", libraryID, libraryID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAssetLibraryBudgetInUse
		}
		now := common.GetTimestamp()
		requestedAt := library.DeleteRequestedAt
		if requestedAt == 0 {
			requestedAt = now
		}
		if err := tx.Model(library).Updates(map[string]any{"enabled": false, "delete_requested_at": requestedAt, "updated_at": now}).Error; err != nil {
			return err
		}
		var ids []int64
		if err := tx.Model(&AssetReplica{}).Where("library_id = ?", libraryID).Order("asset_id asc").Pluck("id", &ids).Error; err != nil {
			return err
		}
		for _, id := range ids {
			asset, replica, err := lockAssetReplica(tx, id)
			if err != nil {
				return err
			}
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
			if err := failAssetIfNoCopyCanFinish(tx, asset, now); err != nil {
				return err
			}
		}
		return nil
	}, AssetDeletionTxOptions())
}

// FinalizeAssetLibraryDeletion keeps credentials until every upstream deletion
// is acknowledged. Upstream groups are retained: a group can contain copies
// moved to another account during merging, and group deletion is cascading.
func FinalizeAssetLibraryDeletion(libraryID int) (finished bool, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		library, err := LockAssetLibraryConnection(tx, libraryID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			finished = true
			return nil
		}
		if err != nil || library.DeleteRequestedAt == 0 {
			return err
		}
		var count int64
		if err := tx.Model(&AssetChannelConfig{}).Where("library_id = ? AND channel_id IN (?)", libraryID, tx.Model(&Channel{}).Select("id")).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrAssetLibraryLinked
		}
		if err := tx.Model(&AssetReplica{}).Where("library_id = ? AND (status <> ? OR status IS NULL OR (locked_by <> ? AND lease_until > ?))", libraryID, AssetReplicaStatusDeleted, "", common.GetTimestamp()).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		for _, value := range []any{&AssetReplica{}, &AssetGroupReplica{}, &AssetChannelConfig{}} {
			if err := tx.Where("library_id = ?", libraryID).Delete(value).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(library).Error; err != nil {
			return err
		}
		finished = true
		return nil
	})
	return finished, err
}

// RebuildAssetLibraryReplicas clears upstream group and asset IDs for a shared
// resource account so every live platform asset is uploaded again from OSS
// without unlinking channels or changing customer asset IDs.
func RebuildAssetLibraryReplicas(libraryID int) error {
	// Reset the groups first: uploads that start while the copies below are
	// being reset must go into fresh upstream groups, not the stale ones.
	if err := DB.Model(&AssetGroupReplica{}).Where("library_id = ?", libraryID).Updates(map[string]any{
		"upstream_group_id": "", "status": AssetReplicaStatusPending, "progress": 0, "last_error": "", "updated_at": common.GetTimestamp(),
	}).Error; err != nil {
		return err
	}
	liveAssets := DB.Model(&MediaAsset{}).Select("id").Where("status IN ?", []string{
		AssetStatusReady, AssetStatusProcessing, AssetStatusSyncFailed,
	})
	var replicaIDs []int64
	if err := DB.Model(&AssetReplica{}).
		Where("library_id = ? AND operation = ? AND status NOT IN ?", libraryID, AssetReplicaOperationSync, []string{
			AssetReplicaStatusDeleted, AssetReplicaStatusRejected, AssetReplicaStatusDeleting,
		}).
		Where("asset_id IN (?)", liveAssets).
		Order("id asc").
		Pluck("id", &replicaIDs).Error; err != nil {
		return err
	}
	const batchSize = 100
	for start := 0; start < len(replicaIDs); start += batchSize {
		batch := replicaIDs[start:min(start+batchSize, len(replicaIDs))]
		if err := DB.Transaction(func(tx *gorm.DB) error {
			now := common.GetTimestamp()
			for _, id := range batch {
				asset, replica, err := lockAssetReplica(tx, id)
				if err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						continue
					}
					return err
				}
				if assetDeletionRequested(asset, replica) ||
					asset.Status == AssetStatusDeleted || asset.Status == AssetStatusUnavailable ||
					replica.Status == AssetReplicaStatusDeleted || replica.Status == AssetReplicaStatusRejected || replica.Status == AssetReplicaStatusDeleting ||
					(replica.LockedBy != "" && replica.LeaseUntil > now) {
					continue
				}
				if err := tx.Model(replica).Updates(map[string]any{
					"upstream_asset_id": "", "status": AssetReplicaStatusPending, "progress": 0,
					"attempts": 0, "last_error": "", "next_sync_at": now,
					"locked_by": "", "lease_until": 0, "created_at": now, "updated_at": now,
				}).Error; err != nil {
					return err
				}
				if asset.Status == AssetStatusSyncFailed {
					if err := tx.Model(asset).Updates(map[string]any{"status": AssetStatusProcessing, "updated_at": now}).Error; err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
