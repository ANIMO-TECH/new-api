package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

const (
	configuredAffinityCacheBudget      = 50 * time.Millisecond
	configuredAffinityCacheUnavailable = "channel_affinity_cache_unavailable"
)

var configuredAffinityCache = sync.OnceValue(func() *cachex.HybridCache[int] {
	return cachex.NewHybridCache(cachex.HybridCacheConfig[int]{
		Namespace:    cachex.Namespace("new-api:channel_affinity:channel:v1"),
		Redis:        common.RDB,
		RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil },
		RedisCodec:   cachex.IntCodec{},
		Memory: func() *hot.HotCache[string, int] {
			return hot.NewHotCache[string, int](hot.LRU, 100_000).
				WithTTL(time.Hour).WithJanitor().Build()
		},
	})
})

func configuredAffinityContext(c *gin.Context, channel *model.Channel, modelName, group string) (channelAffinityMeta, bool) {
	policy := channel.GetSetting().ChannelAffinity
	if policy == nil || !policy.Enabled || policy.Validate() != nil {
		return channelAffinityMeta{}, false
	}
	source := operation_setting.ChannelAffinityKeySource{Type: policy.KeySource}
	field := policy.KeyName
	if policy.KeySource == "request_header" {
		source.Key = field
		field = strings.ToLower(field)
	} else {
		source.Path = field
	}
	value := extractChannelAffinityValue(c, source)
	if value == "" {
		return channelAffinityMeta{}, false
	}
	keyInput := fmt.Sprintf("%d|%q|%q|%q|%q|%q", c.GetInt("id"), group, modelName, source.Type, field, value)
	priority := channel.GetPriority()
	key := common.GenerateHMAC(fmt.Sprintf("%s|%d", keyInput, priority))
	return channelAffinityMeta{
		CacheKey:       key,
		LegacyCacheKey: common.GenerateHMAC(keyInput),
		ChannelID:      channel.Id,
		Priority:       priority,
		TTLSeconds:     policy.TTLSeconds,
		RuleName:       "channel",
		KeySourceType:  source.Type,
		KeySourceKey:   source.Key,
		KeySourcePath:  source.Path,
		KeyFingerprint: key[:8],
		UsingGroup:     group,
		ModelName:      modelName,
		RequestPath:    c.Request.URL.Path,
	}, true
}

// selectChannelByAffinity applies affinity within the priority chosen by normal routing.
func selectChannelByAffinity(param *RetryParam, selected *model.Channel, group string, attempted []int) *model.Channel {
	c := param.Ctx
	ClearConfiguredAffinity(c)
	if selected == nil || c.Request == nil || c.GetBool(configuredAffinityCacheUnavailable) {
		return selected
	}
	channels, err := model.GetConfiguredAffinityCandidates(group, param.ModelName, param.RequestPath, selected.GetPriority())
	if err != nil {
		return selected
	}
	excluded := make(map[int]struct{}, len(attempted))
	for _, id := range attempted {
		excluded[id] = struct{}{}
	}
	type candidate struct {
		channel *model.Channel
		meta    channelAffinityMeta
	}
	var eligible []candidate
	var keys []string
	seenKeys := make(map[string]struct{})
	for _, channel := range channels {
		if _, tried := excluded[channel.Id]; tried {
			continue
		}
		meta, ok := configuredAffinityContext(c, channel, param.ModelName, group)
		if !ok {
			continue
		}
		eligible = append(eligible, candidate{channel: channel, meta: meta})
		for _, key := range [...]string{meta.CacheKey, meta.LegacyCacheKey} {
			if _, seen := seenKeys[key]; !seen {
				seenKeys[key] = struct{}{}
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return selected
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), configuredAffinityCacheBudget)
	defer cancel()
	bindings, err := configuredAffinityCache().GetMany(ctx, keys)
	if err != nil {
		c.Set(configuredAffinityCacheUnavailable, true)
		return selected
	}
	var legacy *candidate
	var selectedMeta *channelAffinityMeta
	for i := range eligible {
		item := &eligible[i]
		if bindings[item.meta.CacheKey] == item.channel.Id {
			setChannelAffinityContext(c, item.meta)
			MarkChannelAffinityUsed(c, group, item.channel.Id)
			return item.channel
		}
		if legacy == nil && bindings[item.meta.CacheKey] == 0 && bindings[item.meta.LegacyCacheKey] == item.channel.Id {
			legacy = item
		}
		if item.channel.Id == selected.Id {
			selectedMeta = &item.meta
		}
	}
	if legacy != nil {
		setChannelAffinityContext(c, legacy.meta)
		MarkChannelAffinityUsed(c, group, legacy.channel.Id)
		return legacy.channel
	}
	if selectedMeta != nil {
		setChannelAffinityContext(c, *selectedMeta)
	}
	return selected
}

func RecordConfiguredAffinity(c *gin.Context, channelID int) {
	meta, ok := getChannelAffinityMeta(c)
	if !ok || meta.ChannelID != channelID || c.Request.Context().Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), configuredAffinityCacheBudget)
	defer cancel()
	if err := configuredAffinityCache().SetWithTTLContext(ctx, meta.CacheKey, channelID, time.Duration(meta.TTLSeconds)*time.Second); err != nil {
		common.SysError("could not record channel affinity: " + err.Error())
	}
}
