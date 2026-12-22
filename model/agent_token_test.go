package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentKeyCannotAuthenticateFromRedis(t *testing.T) {
	useUserCacheMiniRedis(t)
	kind := AgentSystemType
	token := Token{Id: 42, UserId: 7, Key: "desktopkey", SystemType: &kind, Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1}
	_, err := cacheInitToken(token)
	require.NoError(t, err)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, token.SystemType, cached.SystemType)
	_, err = ValidateUserToken(token.Key)
	assert.ErrorIs(t, err, ErrTokenInvalid)
}
