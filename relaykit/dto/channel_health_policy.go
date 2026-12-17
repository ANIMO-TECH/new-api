package dto

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"time"
)

// Keep probe delays exact in the JSON preview and leave room to add the Unix timestamp.
const maxRecoveryDelaySeconds = 1<<53 - 1

type ChannelHealthPolicy struct {
	SlowAfterSeconds          int     `json:"slow_after_seconds"`
	MinTokensPerSecond        float64 `json:"min_tokens_per_second"`
	ConsecutiveFailures       int     `json:"consecutive_failures"`
	WindowMinutes             int     `json:"window_minutes"`
	FailureRatePercent        int     `json:"failure_rate_percent"`
	MinSamples                int     `json:"min_samples"`
	IgnoredStatusCodes        *[]int  `json:"ignored_status_codes,omitempty"`
	RecoveryScheduleFormula   string  `json:"recovery_schedule_formula,omitempty"`
	RecoveryDelaySeconds      int     `json:"recovery_delay_seconds"`
	RecoveryBackoffMultiplier float64 `json:"recovery_backoff_multiplier,omitempty"`
	RecoveryBackoffFormula    string  `json:"recovery_backoff_formula,omitempty"`
	RecoveryTimeoutSeconds    int     `json:"recovery_timeout_seconds"`
	RecoveryMaxAttempts       int     `json:"recovery_max_attempts"`
	RecoveryChecks            int     `json:"recovery_checks"`
}

func (p ChannelHealthPolicy) Validate() error {
	if p.SlowAfterSeconds < 0 || p.SlowAfterSeconds > 3600 ||
		math.IsNaN(p.MinTokensPerSecond) || p.MinTokensPerSecond < 0 || p.MinTokensPerSecond > 10000 ||
		(p.SlowAfterSeconds == 0) != (p.MinTokensPerSecond == 0) {
		return errors.New("set both channel health performance thresholds, or set both to zero")
	}
	if p.ConsecutiveFailures < 0 || p.ConsecutiveFailures > 100 ||
		p.WindowMinutes < 1 || p.WindowMinutes > 60 ||
		p.FailureRatePercent < 0 || p.FailureRatePercent > 100 ||
		p.MinSamples < 1 || p.MinSamples > 10000 ||
		(p.ConsecutiveFailures == 0 && p.FailureRatePercent == 0) {
		return errors.New("invalid channel health disable rule")
	}
	if p.RecoveryTimeoutSeconds < 1 || p.RecoveryTimeoutSeconds > 600 ||
		p.RecoveryChecks < 1 || p.RecoveryChecks > 10 {
		return errors.New("invalid channel health recovery limits")
	}
	if p.IgnoredStatusCodes != nil {
		for _, code := range *p.IgnoredStatusCodes {
			if code < 100 || code > 599 {
				return errors.New("ignored channel health status codes must be between 100 and 599")
			}
		}
	}
	if p.RecoveryScheduleFormula == "" && p.RecoveryBackoffFormula == "" {
		return p.validateLegacyRecoverySettings()
	}
	_, err := p.PreviewRecoveryBackoff()
	return err
}

func (p ChannelHealthPolicy) IgnoresStatusCode(code int) bool {
	if p.IgnoredStatusCodes == nil {
		return code == http.StatusBadRequest || code == http.StatusUnprocessableEntity
	}
	return slices.Contains(*p.IgnoredStatusCodes, code)
}

func (p ChannelHealthPolicy) RecoveryDelayBeforeRound(failedRounds int) (int64, error) {
	if p.RecoveryScheduleFormula != "" {
		program, err := p.compileScheduleFormula(failedRounds)
		if err != nil {
			return 0, err
		}
		return p.evaluateRecoveryBackoff(program, failedRounds)
	}
	if p.RecoveryMaxAttempts > 0 && failedRounds >= p.RecoveryMaxAttempts {
		return 0, nil
	}
	return p.RecoveryBackoffDelaySeconds(failedRounds), nil
}

func (p ChannelHealthPolicy) RecoveryBackoffDelaySeconds(failedRounds int) int64 {
	if p.RecoveryDelaySeconds == 0 {
		return 0
	}
	if p.RecoveryBackoffFormula != "" {
		if program, err := compileRecoveryBackoff(p.RecoveryBackoffFormula, p.recoveryBackoffVariables(failedRounds)); err == nil {
			delay, _ := p.recoveryBackoffDelay(program, failedRounds)
			return delay
		}
	}
	return p.multiplierDelaySeconds(failedRounds)
}

func (p ChannelHealthPolicy) validateLegacyRecoverySettings() error {
	if p.RecoveryDelaySeconds < 0 || int64(p.RecoveryDelaySeconds) > maxRecoveryDelaySeconds {
		return errors.New("channel health recovery delay must be a non-negative safe integer")
	}
	if p.RecoveryMaxAttempts < 0 || p.RecoveryMaxAttempts > 1000 {
		return errors.New("invalid maximum recovery attempts")
	}
	if multiplier := p.RecoveryBackoffMultiplier; multiplier != 0 && !(multiplier >= 1 && multiplier <= 10) {
		return errors.New("channel health recovery backoff multiplier must be between 1 and 10")
	}
	return nil
}

func (p ChannelHealthPolicy) multiplierDelaySeconds(failedRounds int) int64 {
	multiplier := p.RecoveryBackoffMultiplier
	if multiplier == 0 {
		multiplier = 2
	}
	delay := float64(p.RecoveryDelaySeconds) * math.Pow(multiplier, float64(failedRounds))
	return int64(math.Round(min(float64(maxRecoveryDelaySeconds), delay)))
}

type ChannelHealthResult uint8

const (
	ChannelHealthNormal ChannelHealthResult = iota
	ChannelHealthFailed
	ChannelHealthSlow
)

type ChannelHealthMeasurement struct {
	Settled      bool
	OutputTokens int
	Elapsed      time.Duration
}

func (p ChannelHealthPolicy) Classify(m ChannelHealthMeasurement) ChannelHealthResult {
	if !m.Settled {
		return ChannelHealthFailed
	}
	if p.SlowAfterSeconds > 0 && p.MinTokensPerSecond > 0 && m.OutputTokens > 0 &&
		m.Elapsed > time.Duration(p.SlowAfterSeconds)*time.Second &&
		float64(m.OutputTokens)/m.Elapsed.Seconds() < p.MinTokensPerSecond {
		return ChannelHealthSlow
	}
	return ChannelHealthNormal
}
