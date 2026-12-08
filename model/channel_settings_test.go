package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelValidateSettingsRejectsInvalidHTTPTransport(t *testing.T) {
	tests := []struct {
		name    string
		setting dto.ChannelSettings
		wantErr string
	}{
		{
			name:    "auto with shards is valid",
			setting: dto.ChannelSettings{HTTPProtocol: "auto", HTTP2ConnectionShards: 4},
		},
		{
			name:    "http1 with shards greater than one rejected",
			setting: dto.ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2},
			wantErr: "http2_connection_shards",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetSetting(tt.setting)
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestChannelValidateSettingsKimiPassthroughContract(t *testing.T) {
	nonEmpty := `{"temperature":1}`
	tests := []struct {
		name          string
		channelType   int
		setting       dto.ChannelSettings
		paramOverride *string
		wantErr       string
	}{
		{
			name:        "OpenAI channel accepts passthrough",
			channelType: constant.ChannelTypeOpenAI,
			setting:     dto.ChannelSettings{MoonshotFacadeMode: dto.MoonshotFacadeModeKimiPassthrough},
		},
		{
			name:        "unknown mode rejected",
			channelType: constant.ChannelTypeOpenAI,
			setting:     dto.ChannelSettings{MoonshotFacadeMode: "native"},
			wantErr:     "moonshot_facade_mode",
		},
		{
			name:        "non OpenAI channel rejected",
			channelType: constant.ChannelTypeAnthropic,
			setting:     dto.ChannelSettings{MoonshotFacadeMode: dto.MoonshotFacadeModeKimiPassthrough},
			wantErr:     "only supported by OpenAI channels",
		},
		{
			name:        "response rewriting rejected",
			channelType: constant.ChannelTypeOpenAI,
			setting: dto.ChannelSettings{
				MoonshotFacadeMode: dto.MoonshotFacadeModeKimiPassthrough,
				ForceFormat:        true,
			},
			wantErr: "request or response rewriting",
		},
		{
			name:          "parameter overrides rejected",
			channelType:   constant.ChannelTypeOpenAI,
			setting:       dto.ChannelSettings{MoonshotFacadeMode: dto.MoonshotFacadeModeKimiPassthrough},
			paramOverride: &nonEmpty,
			wantErr:       "parameter overrides",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: tt.channelType, ParamOverride: tt.paramOverride}
			channel.SetSetting(tt.setting)

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestChannelValidateSettingsRejectsInvalidVideoContentDeliveryMode(t *testing.T) {
	channel := &Channel{Type: constant.ChannelTypeDoubaoVideo}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		VideoContentDeliveryMode: "download",
	})

	err := channel.ValidateSettings()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "video_content_delivery_mode")
}

func TestChannelValidateSettingsAllowsBase64StagingForVideoChannels(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeVolcNative,
		constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeBGWHCM,
	} {
		channel := &Channel{Type: channelType}
		channel.SetOtherSettings(dto.ChannelOtherSettings{
			Base64Staging: &dto.Base64StagingSettings{
				Enabled:       true,
				StoragePolicy: StoragePolicyRelayMediaTemp,
				Models:        []string{"wan3.0-video-480p"},
			},
		})

		require.NoError(t, channel.ValidateSettings())
	}
}

func TestChannelValidateSettingsRejectsBase64StagingForOtherChannels(t *testing.T) {
	channel := &Channel{Type: constant.ChannelTypeOpenAI}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		Base64Staging: &dto.Base64StagingSettings{Enabled: true},
	})

	err := channel.ValidateSettings()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Volc Native, DoubaoVideo, and BGWHCM")
}

func TestChannelGetOtherSettingsBGWHCMBase64StagingDefaultAndExplicitDisable(t *testing.T) {
	t.Run("BGWHCM defaults to Base64 staging enabled with relay_media_temp", func(t *testing.T) {
		for _, rawSettings := range []string{"", "{}"} {
			ch := &Channel{Type: constant.ChannelTypeBGWHCM, OtherSettings: rawSettings}
			require.NoError(t, ch.ValidateSettings())
			got := ch.GetOtherSettings()
			require.NotNil(t, got.Base64Staging)
			assert.True(t, got.Base64Staging.Enabled)
			assert.Equal(t, StoragePolicyRelayMediaTemp, got.Base64Staging.StoragePolicy)
			assert.True(t, got.IsBase64StagingEnabled("wan3.0-video-480p"))
		}
	})

	t.Run("BGWHCM explicit enabled=false overrides default and persists in JSON", func(t *testing.T) {
		ch := &Channel{Type: constant.ChannelTypeBGWHCM}
		ch.SetOtherSettings(dto.ChannelOtherSettings{
			Base64Staging: &dto.Base64StagingSettings{Enabled: false},
		})
		assert.JSONEq(t, `{"base64_staging":{"enabled":false}}`, ch.OtherSettings)
		require.NoError(t, ch.ValidateSettings())

		got := ch.GetOtherSettings()
		require.NotNil(t, got.Base64Staging)
		assert.False(t, got.Base64Staging.Enabled)
		assert.False(t, got.IsBase64StagingEnabled("wan3.0-video-480p"))
	})

	t.Run("BGWHCM explicit model allowlist is preserved", func(t *testing.T) {
		ch := &Channel{
			Type:          constant.ChannelTypeBGWHCM,
			OtherSettings: `{"base64_staging":{"enabled":true,"models":["wan3.0-video-480p"]}}`,
		}
		require.NoError(t, ch.ValidateSettings())
		got := ch.GetOtherSettings()
		assert.True(t, got.IsBase64StagingEnabled("wan3.0-video-480p"))
		assert.False(t, got.IsBase64StagingEnabled("wan3.0-video-720p"))
	})

	t.Run("Volc Native and DoubaoVideo remain default disabled", func(t *testing.T) {
		for _, channelType := range []int{constant.ChannelTypeVolcNative, constant.ChannelTypeDoubaoVideo} {
			ch := &Channel{Type: channelType, OtherSettings: "{}"}
			got := ch.GetOtherSettings()
			assert.Nil(t, got.Base64Staging)
			assert.False(t, got.IsBase64StagingEnabled("doubao-seedance-2-0-260128"))
		}
	})
}

func TestAdvancedCustomChannelRequiresModelListRouteOnlyWhenUpdateChecksEnabled(t *testing.T) {
	inferenceRoute := dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}

	tests := []struct {
		name          string
		checksEnabled bool
		routes        []dto.AdvancedCustomRoute
		wantErr       string
	}{
		{
			name:   "legacy channel without discovery route remains valid",
			routes: []dto.AdvancedCustomRoute{inferenceRoute},
		},
		{
			name:          "enabled checks require discovery route",
			checksEnabled: true,
			routes:        []dto.AdvancedCustomRoute{inferenceRoute},
			wantErr:       dto.AdvancedCustomModelListPath,
		},
		{
			name:          "enabled checks accept discovery route",
			checksEnabled: true,
			routes: []dto.AdvancedCustomRoute{
				inferenceRoute,
				{
					IncomingPath: dto.AdvancedCustomModelListPath,
					UpstreamPath: dto.AdvancedCustomModelListPath,
					Converter:    "none",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateCheckEnabled: tt.checksEnabled,
				AdvancedCustom: &dto.AdvancedCustomConfig{
					Routes: tt.routes,
				},
			})

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
