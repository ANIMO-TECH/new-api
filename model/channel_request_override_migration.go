package model

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

func MigrateChannelRequestOverrideRules() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockChannelAffinityConfig(tx); err != nil {
			return err
		}
		var state Option
		if err := tx.Where(&Option{Key: channelAffinityStateKey}).Take(&state).Error; err != nil {
			return err
		}
		if state.Value == "1" {
			return nil
		}

		legacy := operation_setting.LegacyChannelAffinityDefaults()
		var options []Option
		if err := tx.Where(commonKeyCol+" IN ?", []string{
			"channel_affinity_setting.enabled",
			"channel_affinity_setting.rules",
		}).Find(&options).Error; err != nil {
			return err
		}
		for _, option := range options {
			switch option.Key {
			case "channel_affinity_setting.enabled":
				enabled, err := strconv.ParseBool(option.Value)
				if err != nil {
					return fmt.Errorf("read previous channel affinity switch: %w", err)
				}
				legacy.Enabled = enabled
			case "channel_affinity_setting.rules":
				legacy.Rules = nil
				if err := common.UnmarshalJsonStr(option.Value, &legacy.Rules); err != nil {
					return fmt.Errorf("read previous channel affinity rules: %w", err)
				}
			}
		}

		if legacy.Enabled {
			if err := migrateChannelRequestOverrides(tx, legacy.Rules); err != nil {
				return err
			}
		}
		retiredOptions := []string{
			"channel_affinity_setting.enabled",
			"channel_affinity_setting.default_ttl_seconds",
			"channel_affinity_setting.keep_on_channel_disabled",
			"channel_affinity_setting.max_entries",
			"channel_affinity_setting.rules",
		}
		if err := tx.Where(commonKeyCol+" IN ?", retiredOptions).Delete(&Option{}).Error; err != nil {
			return err
		}
		return tx.Model(&state).UpdateColumn("value", "1").Error
	})
}

func migrateChannelRequestOverrides(tx *gorm.DB, rules []operation_setting.ChannelAffinityRule) error {
	overrides := make([]dto.ChannelRequestOverrideRule, 0, len(rules))
	hasTemplate := false
	for _, rule := range rules {
		hasTemplate = hasTemplate || len(rule.ParamOverrideTemplate) != 0
		sources := make([]dto.ChannelRequestOverrideKeySource, 0, len(rule.KeySources))
		for _, source := range rule.KeySources {
			sources = append(sources, dto.ChannelRequestOverrideKeySource(source))
		}
		overrides = append(overrides, dto.ChannelRequestOverrideRule{
			ModelRegex: rule.ModelRegex, PathRegex: rule.PathRegex, UserAgentInclude: rule.UserAgentInclude,
			KeySources: sources, ValueRegex: rule.ValueRegex, Parameters: rule.ParamOverrideTemplate,
		})
	}
	if !hasTemplate {
		return nil
	}
	rawOverrides, err := common.Marshal(overrides)
	if err != nil {
		return err
	}

	var channels []Channel
	if err := tx.Select("id", "models", "setting").Find(&channels).Error; err != nil {
		return err
	}
	for _, channel := range channels {
		if channel.Models == "" {
			continue
		}
		var settings map[string]json.RawMessage
		if channel.Setting != nil && *channel.Setting != "" {
			if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
				return fmt.Errorf("read settings for channel %d: %w", channel.Id, err)
			}
		}
		if settings == nil {
			settings = make(map[string]json.RawMessage)
		}
		const field = "request_override_rules"
		if _, exists := settings[field]; exists {
			continue
		}
		// Keep the rule order and request-time matching, including model aliases
		// and an earlier matching rule that has an empty template.
		settings[field] = rawOverrides
		encoded, err := common.Marshal(settings)
		if err != nil {
			return err
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).UpdateColumn("setting", string(encoded)).Error; err != nil {
			return err
		}
	}
	return nil
}
