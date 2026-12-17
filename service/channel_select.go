package service

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type RetryParam struct {
	Ctx                 *gin.Context
	TokenGroup          string
	ModelName           string
	RequestPath         string
	Retry               *int
	attemptedChannelIDs map[int]struct{}
	resetNextTry        bool
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

func (p *RetryParam) attemptedChannels() []int {
	attempted := make(map[int]struct{}, len(p.attemptedChannelIDs))
	for channelID := range p.attemptedChannelIDs {
		attempted[channelID] = struct{}{}
	}
	if p.Ctx != nil {
		for _, rawChannelID := range p.Ctx.GetStringSlice("use_channel") {
			channelID, err := strconv.Atoi(rawChannelID)
			if err == nil && channelID > 0 {
				attempted[channelID] = struct{}{}
			}
		}
	}
	if len(attempted) == 0 {
		return nil
	}
	channelIDs := make([]int, 0, len(attempted))
	for channelID := range attempted {
		channelIDs = append(channelIDs, channelID)
	}
	return channelIDs
}

func (p *RetryParam) markChannelAttempted(channel *model.Channel) {
	if channel == nil || channel.Id <= 0 {
		return
	}
	if p.attemptedChannelIDs == nil {
		p.attemptedChannelIDs = make(map[int]struct{})
	}
	p.attemptedChannelIDs[channel.Id] = struct{}{}
}

// CacheGetRandomSatisfiedChannel picks the highest remaining priority in the
// selected group and prefers a matching affinity within that priority.
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	attempted := param.attemptedChannels()

	if param.TokenGroup == "auto" {
		autoGroups := GetRequestAutoGroups(param.Ctx, userGroup)
		if len(autoGroups) == 0 {
			return nil, selectGroup, errors.New("auto groups is not enabled")
		}

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}

		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			groupRetry := param.GetRetry()
			// If moved to a new group, reset groupRetry and update startRetryIndex
			// 如果切换到新分组，重置 groupRetry 并更新 startRetryIndex
			if i > startGroupIndex {
				groupRetry = 0
			}
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, groupRetry: %d", autoGroup, groupRetry)

			channel, _ = model.GetRandomSatisfiedChannel(autoGroup, param.ModelName, 0, param.RequestPath, attempted...)
			if channel == nil {
				if !crossGroupRetry && common.GetContextKeyString(param.Ctx, constant.ContextKeyAutoGroup) == autoGroup {
					return nil, autoGroup, nil
				}
				// Current group has no available channel for this model, try next group
				// 当前分组没有该模型的可用渠道，尝试下一个分组
				logger.LogDebug(param.Ctx, "No untried channel in group %s for model %s, trying next group", autoGroup, param.ModelName)
				// 重置状态以尝试下一个分组
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				continue
			}
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			selectGroup = autoGroup
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)

			// Prepare state for next retry
			// 为下一次重试准备状态
			if crossGroupRetry && groupRetry >= common.RetryTimes {
				// Current group has exhausted all retries, prepare to switch to next group
				// This request still uses current group, but next retry will use next group
				// 当前分组已用完所有重试次数，准备切换到下一个分组
				// 本次请求仍使用当前分组，但下次重试将使用下一个分组
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (groupRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, groupRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				param.ResetRetryNextTry()
			} else {
				// Stay in current group, save current state
				// 保持在当前分组，保存当前状态
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
	} else {
		// Advoo retry policy: exhaust untried channels at the highest remaining
		// priority before falling back to a lower priority tier. Recomputing the
		// highest priority after excluding attempted channels preserves weighted
		// balancing within a tier without selecting the same failed channel again.
		channel, err = model.GetRandomSatisfiedChannel(
			param.TokenGroup,
			param.ModelName,
			0,
			param.RequestPath,
			attempted...,
		)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	channel = selectChannelByAffinity(param, channel, selectGroup, attempted)
	param.markChannelAttempted(channel)
	return channel, selectGroup, nil
}
