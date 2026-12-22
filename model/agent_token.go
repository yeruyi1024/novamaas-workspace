package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AgentSystemType = "agnet"
	AgentTokenName  = "novapath"
)

var ErrSystemToken = errors.New("system token operation is not allowed")

func IsReservedTokenName(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), AgentTokenName)
}

func GetAgentToken(userID int) (*Token, error) {
	if userID <= 0 {
		return nil, ErrTokenInvalid
	}
	var token Token
	err := DB.Where("user_id = ? AND system_type = ?", userID, AgentSystemType).First(&token).Error
	return &token, err
}

// GetOrCreateAgentToken preserves restrictions even if an old record was soft deleted.
// The caller must still check token status, quota and permissions before inference.
func GetOrCreateAgentToken(userID int) (*Token, error) {
	if userID <= 0 {
		return nil, ErrTokenInvalid
	}
	var existing Token
	err := DB.Unscoped().Where("user_id = ? AND system_type = ?", userID, AgentSystemType).First(&existing).Error
	if err == nil {
		if !existing.DeletedAt.Valid {
			return &existing, nil
		}
		if err := invalidateTokenCacheForMutation(existing.Key); err != nil {
			return nil, err
		}
		if err := DB.Unscoped().Model(&existing).Update("deleted_at", nil).Error; err != nil {
			return nil, err
		}
		return GetAgentToken(userID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	key, err := common.GenerateKey()
	if err != nil {
		return nil, err
	}
	kind := AgentSystemType
	now := common.GetTimestamp()
	token := &Token{UserId: userID, Name: AgentTokenName, SystemType: &kind, Key: key,
		Status: common.TokenStatusEnabled, CreatedTime: now, AccessedTime: now, ExpiredTime: -1, UnlimitedQuota: true}
	if err := token.Insert(); err != nil {
		// Concurrent first logins compete on the unique (user_id, system_type) index.
		if existing, readErr := GetAgentToken(userID); readErr == nil {
			return existing, nil
		}
		return nil, err
	}
	return token, nil
}
