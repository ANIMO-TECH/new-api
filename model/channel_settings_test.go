package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelValidateSettingsChecksCodexOAuthTokenURL(t *testing.T) {
	for _, endpoint := range []string{"", "http://gateway.internal:8080/auth.openai.com/oauth/token", "https://auth.openai.com/oauth/token"} {
		channel := &Channel{}
		channel.SetSetting(dto.ChannelSettings{CodexOAuthTokenURL: endpoint})
		require.NoError(t, channel.ValidateSettings())
	}
	for _, endpoint := range []string{"/oauth/token", "ftp://auth.example/token", "https://auth.example:0/token", "https://auth.example:65536/token", "https://user:secret@auth.example/token", "https://auth.example/token?secret=x", "https://auth.example/token#fragment"} {
		channel := &Channel{}
		channel.SetSetting(dto.ChannelSettings{CodexOAuthTokenURL: endpoint})
		require.Error(t, channel.ValidateSettings(), endpoint)
	}
}

func TestChannelValidateSettingsChecksAffinityRetryCount(t *testing.T) {
	channel := &Channel{}
	require.NoError(t, channel.ValidateSettings())
	require.Equal(t, 1, channel.GetSetting().AffinityRetries())
	for _, count := range []int{0, 1, dto.MaxChannelAffinityRetries} {
		channel.SetSetting(dto.ChannelSettings{AffinityRetryCount: common.GetPointer(count)})
		require.NoError(t, channel.ValidateSettings())
		require.Equal(t, count, channel.GetSetting().AffinityRetries())
	}
	for _, count := range []int{-1, dto.MaxChannelAffinityRetries + 1} {
		channel.SetSetting(dto.ChannelSettings{AffinityRetryCount: common.GetPointer(count)})
		require.ErrorContains(t, channel.ValidateSettings(), "affinity_retry_count")
	}
}

func TestChannelValidateSettingsChecksUpstreamAffinityKeyWindow(t *testing.T) {
	channel := &Channel{}
	require.NoError(t, channel.ValidateSettings())
	require.Zero(t, channel.GetSetting().UpstreamAffinityKeyWindowMinutes)

	channel.SetSetting(dto.ChannelSettings{UpstreamAffinityKeyWindowMinutes: 70})
	require.NoError(t, channel.ValidateSettings())
	require.Equal(t, 70, channel.GetSetting().UpstreamAffinityKeyWindowMinutes)

	channel.SetSetting(dto.ChannelSettings{UpstreamAffinityKeyWindowMinutes: -1})
	require.ErrorContains(t, channel.ValidateSettings(), "upstream_affinity_key_window_minutes")
}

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
