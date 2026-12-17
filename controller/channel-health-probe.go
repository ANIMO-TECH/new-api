package controller

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

type channelHealthProbeSummary struct {
	Tested    int `json:"tested"`
	Recovered int `json:"recovered"`
	Failed    int `json:"failed"`
	Skipped   int `json:"skipped"`
	Exhausted int `json:"exhausted"`
}

type channelHealthProbeResult struct {
	recovered bool
	failed    bool
	skipped   bool
	exhausted bool
}

func PreviewChannelRecoveryBackoff(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var request struct {
		ScheduleFormula     string  `json:"recovery_schedule_formula"`
		Formula             string  `json:"recovery_backoff_formula"`
		Multiplier          float64 `json:"recovery_backoff_multiplier"`
		InitialDelaySeconds int     `json:"recovery_delay_seconds"`
		MaxAttempts         int     `json:"recovery_max_attempts"`
		StartRound          *int    `json:"start_round"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorMsg(c, "invalid backoff preview request")
		return
	}
	policy := dto.ChannelHealthPolicy{
		RecoveryScheduleFormula:   request.ScheduleFormula,
		RecoveryBackoffFormula:    request.Formula,
		RecoveryBackoffMultiplier: request.Multiplier,
		RecoveryDelaySeconds:      request.InitialDelaySeconds,
		RecoveryMaxAttempts:       request.MaxAttempts,
	}
	var (
		delays    []int64
		err       error
		nextRound int
	)
	startRound := 1
	if request.StartRound == nil {
		delays, err = policy.PreviewRecoveryBackoff()
	} else {
		startRound = *request.StartRound
		delays, nextRound, err = policy.PreviewRecoveryBackoffPage(startRound)
	}
	if err != nil && (request.StartRound == nil || delays == nil) {
		common.ApiError(c, err)
		return
	}
	type previewRound struct {
		Round   int   `json:"round"`
		Seconds int64 `json:"seconds"`
	}
	rounds := make([]previewRound, len(delays))
	for i, delay := range delays {
		rounds[i] = previewRound{Round: startRound + i, Seconds: delay}
	}
	type previewCalculationError struct {
		Round   int    `json:"round"`
		Message string `json:"message"`
	}
	response := struct {
		Rounds           []previewRound           `json:"rounds"`
		NextRound        int                      `json:"next_round,omitempty"`
		CalculationError *previewCalculationError `json:"calculation_error,omitempty"`
	}{Rounds: rounds, NextRound: nextRound}
	if err != nil {
		response.CalculationError = &previewCalculationError{
			Round:   startRound + len(delays),
			Message: err.Error(),
		}
	}
	common.ApiSuccess(c, response)
}

func runChannelHealthProbeTask(ctx context.Context, report func(processed, total int)) (channelHealthProbeSummary, error) {
	const concurrency = 4
	states, err := model.ListDueChannelPolicyProbes(common.GetTimestamp(), concurrency*100)
	if err != nil {
		return channelHealthProbeSummary{}, err
	}
	if len(states) == 0 {
		if report != nil {
			report(0, 0)
		}
		return channelHealthProbeSummary{}, nil
	}
	testUserID, err := resolveChannelTestUserID(nil)
	if err != nil {
		return channelHealthProbeSummary{}, err
	}

	jobs := make(chan *model.ChannelHealthProbeState)
	results := make(chan channelHealthProbeResult)
	workerCount := min(concurrency, len(states))
	var workers sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for state := range jobs {
				results <- executeChannelHealthProbe(ctx, state, testUserID)
			}
		}()
	}
	go func() {
		defer close(results)
		for _, state := range states {
			select {
			case <-ctx.Done():
				close(jobs)
				workers.Wait()
				return
			case jobs <- state:
			}
		}
		close(jobs)
		workers.Wait()
	}()

	summary := channelHealthProbeSummary{}
	processed := 0
	for result := range results {
		processed++
		summary.Tested++
		if result.recovered {
			summary.Recovered++
		}
		if result.failed {
			summary.Failed++
		}
		if result.skipped {
			summary.Skipped++
		}
		if result.exhausted {
			summary.Exhausted++
		}
		if report != nil {
			report(processed, len(states))
		}
	}
	return summary, nil
}

func executeChannelHealthProbe(parent context.Context, state *model.ChannelHealthProbeState, testUserID int) channelHealthProbeResult {
	current, err := model.IsCurrentChannelHealthProbeState(state)
	if err != nil || !current {
		return channelHealthProbeResult{skipped: true}
	}
	channel, key, eligible, err := model.ResolveChannelHealthProbeTarget(state)
	if err != nil || !eligible {
		_, _ = model.RemoveChannelHealthProbeState(state)
		return channelHealthProbeResult{skipped: true}
	}
	policy := channel.GetSetting().HealthPolicy
	if policy == nil || policy.Validate() != nil {
		return channelHealthProbeResult{skipped: true}
	}

	probeChannel := *channel
	probeChannel.Key = key
	probeChannel.Keys = nil
	probeChannel.ChannelInfo = model.ChannelInfo{}
	var result testResult
	for range policy.RecoveryChecks {
		if parent.Err() != nil {
			return channelHealthProbeResult{skipped: true}
		}
		current, err := model.IsCurrentChannelHealthProbeState(state)
		if err != nil || !current {
			return channelHealthProbeResult{skipped: true}
		}
		probeContext, cancel := context.WithTimeout(parent, time.Duration(policy.RecoveryTimeoutSeconds)*time.Second)
		result = testChannel(probeContext, &probeChannel, testUserID, "", "", false)
		cancel()
		if !passedChannelRecoveryCheck(*policy, result) {
			break
		}
	}

	if parent.Err() != nil {
		return channelHealthProbeResult{skipped: true}
	}
	current, err = model.IsCurrentChannelHealthProbeState(state)
	if err != nil || !current {
		return channelHealthProbeResult{skipped: true}
	}
	_, _, eligible, err = model.ResolveChannelHealthProbeTarget(state)
	if err != nil || !eligible {
		_, _ = model.RemoveChannelHealthProbeState(state)
		return channelHealthProbeResult{skipped: true}
	}
	health := policy.Classify(result.health)
	if passedChannelRecoveryCheck(*policy, result) {
		recovered, err := model.RecoverChannelHealthPolicy(state, *policy)
		if err != nil {
			common.SysError(fmt.Sprintf("failed to recover channel #%d: %v", channel.Id, err))
		}
		if !recovered {
			return channelHealthProbeResult{skipped: true}
		}
		subject := fmt.Sprintf("通道「%s」（#%d）已由 Advoo 探活恢复", channel.Name, channel.Id)
		service.NotifyRootUser(fmt.Sprintf("advoo_health_probe_recovered_%d", channel.Id), subject, subject)
		return channelHealthProbeResult{recovered: true}
	}

	attempts := state.ProbeAttempts + 1
	stopReason := ""
	nextProbeAt := int64(0)
	if policy.RecoveryScheduleFormula == "" && policy.RecoveryMaxAttempts > 0 && attempts >= policy.RecoveryMaxAttempts {
		stopReason = "已达到最大尝试次数"
	} else if delay, err := policy.RecoveryDelayBeforeRound(state.ConsecutiveFailures + 1); err != nil {
		stopReason = fmt.Sprintf("因退避公式计算失败已停止（%v）", err)
	} else if delay == 0 {
		stopReason = "因退避公式返回 0 已停止"
	} else {
		nextProbeAt = common.GetTimestamp() + delay
	}
	errorCode := ""
	errorMessage := "health probe failed"
	if result.newAPIError != nil {
		errorCode = string(result.newAPIError.GetErrorCode())
		errorMessage = result.newAPIError.Error()
	} else if result.localErr != nil {
		errorMessage = result.localErr.Error()
	} else if health == dto.ChannelHealthSlow {
		errorCode = "low_performance"
	} else {
		errorCode = "missing_settlement"
	}
	updated, _ := model.RecordChannelHealthProbeFailure(state, nextProbeAt, errorCode, errorMessage)
	exhausted := stopReason != ""
	if exhausted && updated {
		subject := fmt.Sprintf("通道「%s」（#%d）Advoo 探活%s", channel.Name, channel.Id, stopReason)
		service.NotifyRootUser(fmt.Sprintf("advoo_health_probe_exhausted_%d", channel.Id), subject, subject)
	}
	return channelHealthProbeResult{failed: true, exhausted: exhausted}
}

func passedChannelRecoveryCheck(policy dto.ChannelHealthPolicy, result testResult) bool {
	return result.localErr == nil && result.newAPIError == nil && policy.Classify(result.health) == dto.ChannelHealthNormal
}
