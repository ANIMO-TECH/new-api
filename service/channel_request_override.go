package service

import (
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func ApplyChannelRequestOverrideRules(c *gin.Context, modelName string, rules []dto.ChannelRequestOverrideRule, base map[string]interface{}) map[string]interface{} {
	for _, rule := range rules {
		if !matchAnyRegexCached(rule.ModelRegex, modelName) ||
			(len(rule.PathRegex) != 0 && !matchAnyRegexCached(rule.PathRegex, c.Request.URL.Path)) ||
			(len(rule.UserAgentInclude) != 0 && !matchAnyIncludeFold(rule.UserAgentInclude, c.Request.UserAgent())) {
			continue
		}
		for _, source := range rule.KeySources {
			value := extractChannelAffinityValue(c, operation_setting.ChannelAffinityKeySource(source))
			if value == "" {
				continue
			}
			if rule.ValueRegex == "" || matchAnyRegexCached([]string{rule.ValueRegex}, value) {
				return mergeChannelOverride(base, rule.Parameters)
			}
			break
		}
	}
	return base
}
