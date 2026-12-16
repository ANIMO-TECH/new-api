package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

const (
	legacyChannelResponsesOption = "global.chat_completions_to_responses_policy"
	channelResponsesMigration    = "migration.channel_responses_v1"
)

type legacyChannelResponsesPolicy struct {
	Enabled       bool     `json:"enabled"`
	AllChannels   bool     `json:"all_channels"`
	ChannelIDs    []int    `json:"channel_ids"`
	ChannelTypes  []int    `json:"channel_types"`
	ModelPatterns []string `json:"model_patterns"`
}

func migrateLegacyChannelResponses(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var option Option
		err := lockForUpdate(tx).Where(&Option{Key: legacyChannelResponsesOption}).Take(&option).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var completed int64
		if err := tx.Model(&Option{}).Where(&Option{Key: channelResponsesMigration}).Count(&completed).Error; err != nil || completed > 0 {
			return err
		}

		var policy legacyChannelResponsesPolicy
		if err := common.UnmarshalJsonStr(option.Value, &policy); err != nil {
			return fmt.Errorf("read previous Chat to Responses policy: %w", err)
		}
		if policy.Enabled {
			var patterns []*regexp.Regexp
			for _, pattern := range policy.ModelPatterns {
				if pattern != "" {
					if expression, err := regexp.Compile(pattern); err == nil {
						patterns = append(patterns, expression)
					}
				}
			}
			if len(patterns) > 0 {
				var channels []Channel
				if err := lockForUpdate(tx).Select("id", "type", "models", "setting").Order("id").Find(&channels).Error; err != nil {
					return err
				}
				for _, channel := range channels {
					if !policy.AllChannels && !slices.Contains(policy.ChannelIDs, channel.Id) && !slices.Contains(policy.ChannelTypes, channel.Type) {
						continue
					}
					if err := moveChannelResponsesModels(tx, &channel, patterns); err != nil {
						return err
					}
				}
			}
		}

		// Keep the previous option for binaries rolled back during deployment.
		return tx.Create(&Option{Key: channelResponsesMigration, Value: "true"}).Error
	})
}

func moveChannelResponsesModels(tx *gorm.DB, channel *Channel, patterns []*regexp.Regexp) error {
	var models []string
	for _, model := range channel.GetModels() {
		if model != "" && !slices.Contains(models, model) && slices.ContainsFunc(patterns, func(pattern *regexp.Regexp) bool {
			return pattern.MatchString(model)
		}) {
			models = append(models, model)
		}
	}
	if len(models) == 0 {
		return nil
	}

	settings := make(map[string]json.RawMessage)
	if channel.Setting != nil && *channel.Setting != "" {
		if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
			return fmt.Errorf("read settings for channel %d: %w", channel.Id, err)
		}
		if settings == nil {
			settings = make(map[string]json.RawMessage)
		}
	}
	const field = "chat_completions_to_responses"
	if _, exists := settings[field]; exists {
		return nil
	}
	value, err := common.Marshal(dto.ChannelChatToResponses{Mode: dto.ChannelChatToResponsesSelected, Models: models})
	if err != nil {
		return err
	}
	settings[field] = value
	encoded, err := common.Marshal(settings)
	if err != nil {
		return err
	}
	return tx.Model(&Channel{}).Where("id = ?", channel.Id).Update("setting", string(encoded)).Error
}
