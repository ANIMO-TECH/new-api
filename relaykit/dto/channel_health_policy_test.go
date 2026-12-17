package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelHealthRecoveryBackoff(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryDelaySeconds: 60, RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
	}
	for _, tc := range []struct {
		name         string
		multiplier   float64
		failedRounds int
		wantSeconds  int64
	}{
		{name: "legacy default", failedRounds: 2, wantSeconds: 240},
		{name: "fixed delay", multiplier: 1, failedRounds: 2, wantSeconds: 60},
		{name: "fractional delay", multiplier: 1.5, failedRounds: 2, wantSeconds: 135},
		{name: "delay over one hour", multiplier: 10, failedRounds: 3, wantSeconds: 60000},
		{name: "numeric overflow", multiplier: 10, failedRounds: 400, wantSeconds: maxRecoveryDelaySeconds},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy.RecoveryBackoffMultiplier = tc.multiplier
			require.NoError(t, policy.Validate())
			assert.Equal(t, tc.wantSeconds, policy.RecoveryBackoffDelaySeconds(tc.failedRounds))
		})
	}

	for _, multiplier := range []float64{0.5, 11} {
		policy.RecoveryBackoffMultiplier = multiplier
		assert.Error(t, policy.Validate(), "multiplier %g", multiplier)
	}
}

func TestChannelHealthRecoveryBackoffFormula(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryDelaySeconds: 60, RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
		RecoveryMaxAttempts: 4, RecoveryBackoffMultiplier: 1.5,
		RecoveryBackoffFormula: "initialDelay + 30 * failedRounds",
	}
	require.NoError(t, policy.Validate())
	preview, err := policy.PreviewRecoveryBackoff()
	require.NoError(t, err)
	assert.Equal(t, []int64{60, 90, 120, 150}, preview)
	assert.Equal(t, int64(120), policy.RecoveryBackoffDelaySeconds(2))

	policy.RecoveryBackoffFormula = "failedRounds < 2 ? initialDelay * 1.5 : min(7200, initialDelay * 200)"
	require.NoError(t, policy.Validate())
	preview, err = policy.PreviewRecoveryBackoff()
	require.NoError(t, err)
	assert.Equal(t, []int64{60, 90, 7200, 7200}, preview)
	assert.Equal(t, int64(7200), policy.RecoveryBackoffDelaySeconds(2))

	policy.RecoveryBackoffFormula = "failedRounds == 7 ? -1 : initialDelay"
	policy.RecoveryMaxAttempts = 0
	require.NoError(t, policy.Validate())
	assert.Equal(t, int64(60), policy.RecoveryBackoffDelaySeconds(1))
	assert.Equal(t, int64(1025), policy.RecoveryBackoffDelaySeconds(7))

	policy.RecoveryDelaySeconds = 7200
	policy.RecoveryBackoffFormula = "initialDelay * 2"
	require.NoError(t, policy.Validate())
	preview, err = policy.PreviewRecoveryBackoff()
	require.NoError(t, err)
	assert.Equal(t, []int64{7200, 14400, 14400, 14400, 14400, 14400}, preview)
}

func TestChannelHealthRecoveryRejectsInvalidFormulas(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryDelaySeconds: 60, RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
	}
	for _, formula := range []string{
		"initialDelay +",
		"initialDelay + retryCount",
		"initialDelay < failedRounds",
		"[1, 2][0]",
		"initialDelay / (failedRounds - 2)",
		"caseWhen(failedRounds < 2, 60)",
		"caseWhen(failedRounds, 60, 120)",
		"1e20",
		"-1",
	} {
		t.Run(formula, func(t *testing.T) {
			policy.RecoveryBackoffFormula = formula
			assert.Error(t, policy.Validate())
		})
	}
}

func TestChannelHealthRecoveryBackoffPreviewPages(t *testing.T) {
	policy := ChannelHealthPolicy{
		RecoveryDelaySeconds: 60, RecoveryMaxAttempts: 35,
		RecoveryBackoffFormula: `caseWhen(
			failedRounds <= 2, initialDelay,
			failedRounds <= 5, initialDelay * 2,
			initialDelay * 4
		)`,
	}
	delays, next, err := policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	require.Len(t, delays, 30)
	assert.Equal(t, []int64{60, 60, 60, 120, 120, 120, 240}, delays[:7])
	assert.Equal(t, 31, next)

	delays, next, err = policy.PreviewRecoveryBackoffPage(next)
	require.NoError(t, err)
	assert.Equal(t, []int64{240, 240, 240, 240, 240}, delays)
	assert.Zero(t, next)

	policy.RecoveryMaxAttempts = 0
	policy.RecoveryBackoffFormula = "caseWhen(failedRounds <= 1, 60, failedRounds <= 2, initialDelay / (failedRounds - 1), 120)"
	delays, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	require.Len(t, delays, 30)
	assert.Equal(t, []int64{60, 60, 60, 120}, delays[:4])
	assert.Equal(t, 31, next)

	_, next, err = policy.PreviewRecoveryBackoffPage(next)
	require.NoError(t, err)
	assert.Equal(t, 61, next)
}

func TestChannelHealthRecoveryFormulaStopsAtZero(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryDelaySeconds: 60, RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
		RecoveryBackoffFormula: "caseWhen(failedRounds >= 5, 0, initialDelay * 2 ^ failedRounds)",
	}
	require.NoError(t, policy.Validate())
	delays, next, err := policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	assert.Equal(t, []int64{60, 120, 240, 480, 960}, delays)
	assert.Zero(t, next)
	assert.Equal(t, int64(960), policy.RecoveryBackoffDelaySeconds(4))
	assert.Zero(t, policy.RecoveryBackoffDelaySeconds(5))

	policy.RecoveryBackoffFormula = "failedRounds >= 30 ? 0 : initialDelay"
	delays, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	assert.Len(t, delays, 30)
	assert.Zero(t, next)

	policy.RecoveryBackoffFormula = "failedRounds >= 35 ? 0 : initialDelay"
	_, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	require.Equal(t, 31, next)
	delays, next, err = policy.PreviewRecoveryBackoffPage(next)
	require.NoError(t, err)
	assert.Len(t, delays, 5)
	assert.Zero(t, next)
}

func TestChannelHealthRecoveryScheduleFormulaControlsFirstAndLaterRounds(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
		RecoveryScheduleFormula: "caseWhen(failedRounds >= 5, 0, 60 * 2 ^ failedRounds)",
		RecoveryDelaySeconds:    7, RecoveryMaxAttempts: 1,
	}
	require.NoError(t, policy.Validate())
	delays, next, err := policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	assert.Equal(t, []int64{60, 120, 240, 480, 960}, delays)
	assert.Zero(t, next)
	for failedRounds, expected := range append(delays, 0) {
		delay, err := policy.RecoveryDelayBeforeRound(failedRounds)
		require.NoError(t, err)
		assert.Equal(t, expected, delay)
	}

	policy.RecoveryScheduleFormula = "0"
	delays, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	assert.Empty(t, delays)
	assert.Zero(t, next)

	policy.RecoveryScheduleFormula = "initialDelay"
	assert.ErrorContains(t, policy.Validate(), "unknown name initialDelay")
}

func TestChannelHealthRecoveryPreviewKeepsValidRoundsWhenFormulaFails(t *testing.T) {
	policy := ChannelHealthPolicy{
		ConsecutiveFailures: 3, WindowMinutes: 10, MinSamples: 20,
		RecoveryTimeoutSeconds: 120, RecoveryChecks: 2,
		RecoveryScheduleFormula: "failedRounds >= 6 ? -1 : 60",
	}
	require.NoError(t, policy.Validate())
	delays, next, err := policy.PreviewRecoveryBackoffPage(1)
	require.ErrorContains(t, err, "after 6 failed round(s)")
	assert.Equal(t, []int64{60, 60, 60, 60, 60, 60}, delays)
	assert.Zero(t, next)

	policy.RecoveryScheduleFormula = "failedRounds >= 30 ? 1e20 : 60"
	delays, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.ErrorContains(t, err, "after 30 failed round(s)")
	assert.Len(t, delays, 30)
	assert.Zero(t, next)

	policy.RecoveryScheduleFormula = "failedRounds >= 35 ? -1 : 60"
	_, next, err = policy.PreviewRecoveryBackoffPage(1)
	require.NoError(t, err)
	require.Equal(t, 31, next)
	delays, next, err = policy.PreviewRecoveryBackoffPage(next)
	require.ErrorContains(t, err, "after 35 failed round(s)")
	assert.Equal(t, []int64{60, 60, 60, 60, 60}, delays)
	assert.Zero(t, next)
}
