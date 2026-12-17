package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelHealthPolicyDisablesAndRecoversWholeChannel(t *testing.T) {
	truncateTables(t)
	policy := dto.ChannelHealthPolicy{
		SlowAfterSeconds: 10, MinTokensPerSecond: 10, ConsecutiveFailures: 3,
		WindowMinutes: 10, MinSamples: 20, RecoveryDelaySeconds: 60,
		RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
	}
	channel := Channel{
		Name: "health-policy", Models: "test-model", Group: "default", Key: "test-a\ntest-b",
		Status: common.ChannelStatusEnabled, AutoBan: common.GetPointer(1),
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
	}
	channel.SetSetting(dto.ChannelSettings{HealthPolicy: &policy})
	require.NoError(t, channel.Insert())

	slow := dto.ChannelHealthMeasurement{Settled: true, OutputTokens: 80, Elapsed: 20 * time.Second}
	normal := dto.ChannelHealthMeasurement{Settled: true, OutputTokens: 200, Elapsed: 20 * time.Second}
	failed := dto.ChannelHealthMeasurement{Elapsed: 2 * time.Second}
	assert.Equal(t, dto.ChannelHealthSlow, policy.Classify(slow))
	assert.Equal(t, dto.ChannelHealthNormal, policy.Classify(normal))
	assert.Equal(t, dto.ChannelHealthFailed, policy.Classify(failed))
	for _, sample := range []dto.ChannelHealthMeasurement{slow, failed, normal, failed, slow} {
		reason, err := RecordChannelHealth(channel.Id, policy, sample)
		require.NoError(t, err)
		assert.Empty(t, reason)
	}
	reason, err := RecordChannelHealth(channel.Id, policy, failed)
	require.NoError(t, err)
	assert.Contains(t, reason, "3 consecutive abnormal requests")
	assert.Contains(t, reason, "no upstream settlement")

	disabled, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusAutoDisabled, disabled.Status)
	var ability Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
	assert.False(t, ability.Enabled)

	probes, err := ListDueChannelPolicyProbes(common.GetTimestamp()+60, 10)
	require.NoError(t, err)
	require.Len(t, probes, 1)
	_, key, eligible, err := ResolveChannelHealthProbeTarget(probes[0])
	require.NoError(t, err)
	assert.True(t, eligible)
	assert.Equal(t, "test-a", key)
	recovered, err := RecoverChannelHealthPolicy(probes[0], policy)
	require.NoError(t, err)
	assert.True(t, recovered)
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
	assert.True(t, ability.Enabled)
	reason, err = RecordChannelHealth(channel.Id, policy, failed)
	require.NoError(t, err)
	assert.Empty(t, reason, "recovery starts a new observation window")
}

func TestChannelHealthFailureRateWaitsForMinimumSamples(t *testing.T) {
	policy := dto.ChannelHealthPolicy{WindowMinutes: 2, FailureRatePercent: 50, MinSamples: 4}
	state := ChannelHealthState{}
	samples := []dto.ChannelHealthResult{
		dto.ChannelHealthFailed, dto.ChannelHealthNormal, dto.ChannelHealthNormal, dto.ChannelHealthFailed,
	}
	for index, sample := range samples {
		reason, err := state.record(policy, sample, 60+int64(index))
		require.NoError(t, err)
		if index < len(samples)-1 {
			assert.Empty(t, reason)
		} else {
			assert.Contains(t, reason, "2 of 4")
		}
	}
	reason, err := state.record(policy, dto.ChannelHealthFailed, 181)
	require.NoError(t, err)
	assert.Empty(t, reason, "expired observations no longer apply")
}
