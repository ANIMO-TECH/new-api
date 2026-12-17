package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func MeasureChannelHealth(c *gin.Context, usage *dto.Usage) dto.ChannelHealthMeasurement {
	measurement := dto.ChannelHealthMeasurement{}
	usage = effectiveBillingUsage(usage)
	if usage == nil || common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) {
		return measurement
	}
	measurement.Settled = usage.TotalTokens > 0 || usage.PromptTokens > 0 || usage.InputTokens > 0 ||
		usage.CompletionTokens > 0 || usage.OutputTokens > 0
	measurement.OutputTokens = max(usage.CompletionTokens, usage.OutputTokens)
	return measurement
}

func EvaluateChannelHealth(channel *model.Channel, policy dto.ChannelHealthPolicy, sample dto.ChannelHealthMeasurement) {
	reason, err := model.RecordChannelHealth(channel.Id, policy, sample)
	if err != nil {
		common.SysError(fmt.Sprintf("failed to evaluate channel health: channel_id=%d, error=%v", channel.Id, err))
	} else if reason != "" {
		notifyChannelDisabled(channel.Id, channel.Name, reason)
	}
}

func notifyChannelDisabled(channelID int, name, reason string) {
	subject := fmt.Sprintf("通道「%s」（#%d）已被禁用", name, channelID)
	content := fmt.Sprintf("%s，原因：%s", subject, reason)
	NotifyRootUser(formatNotifyType(channelID, common.ChannelStatusAutoDisabled), subject, content)
}

func formatNotifyType(channelId int, status int) string {
	return fmt.Sprintf("%s_%d_%d", dto.NotifyTypeChannelUpdate, channelId, status)
}

// disable & notify
func DisableChannel(channelError types.ChannelError, reason string) {
	common.SysLog(fmt.Sprintf("通道「%s」（#%d）发生错误，准备禁用，原因：%s", channelError.ChannelName, channelError.ChannelId, common.LocalLogPreview(reason)))

	// 检查是否启用自动禁用功能
	if !channelError.AutoBan {
		common.SysLog(fmt.Sprintf("通道「%s」（#%d）未启用自动禁用功能，跳过禁用操作", channelError.ChannelName, channelError.ChannelId))
		return
	}

	success := model.UpdateChannelStatus(channelError.ChannelId, channelError.UsingKey, common.ChannelStatusAutoDisabled, reason)
	if success {
		notifyChannelDisabled(channelError.ChannelId, channelError.ChannelName, reason)
	}
}
