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
	key := common.GenerateHMAC(fmt.Sprintf("%d|%q|%q|%q|%q|%q", c.GetInt("id"), group, modelName, source.Type, field, value))
	return channelAffinityMeta{
		CacheKey:       key,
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

func GetConfiguredAffinityChannel(c *gin.Context, modelName string, groups []string) (*model.Channel, string) {
	type candidate struct {
		channel *model.Channel
		meta    channelAffinityMeta
	}
	var eligible []candidate
	var keys []string
	seenKeys := make(map[string]struct{})
	for _, group := range groups {
		channels, err := model.GetConfiguredAffinityCandidates(group, modelName, c.Request.URL.Path)
		if err != nil {
			continue
		}
		for _, channel := range channels {
			meta, ok := configuredAffinityContext(c, channel, modelName, group)
			if !ok {
				continue
			}
			eligible = append(eligible, candidate{channel: channel, meta: meta})
			if _, seen := seenKeys[meta.CacheKey]; !seen {
				seenKeys[meta.CacheKey] = struct{}{}
				keys = append(keys, meta.CacheKey)
			}
		}
	}
	if len(keys) == 0 {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), configuredAffinityCacheBudget)
	defer cancel()
	bindings, err := configuredAffinityCache().GetMany(ctx, keys)
	if err != nil {
		c.Set(configuredAffinityCacheUnavailable, true)
		return nil, ""
	}
	for _, item := range eligible {
		if bindings[item.meta.CacheKey] == item.channel.Id {
			setChannelAffinityContext(c, item.meta)
			MarkChannelAffinityUsed(c, item.meta.UsingGroup, item.channel.Id)
			return item.channel, item.meta.UsingGroup
		}
	}
	return nil, ""
}

func PrepareConfiguredAffinity(c *gin.Context, channel *model.Channel, modelName, group string) {
	if channel == nil || c.GetBool(configuredAffinityCacheUnavailable) || IsChannelSelectedByAffinity(c, channel.Id) {
		return
	}
	if meta, ok := configuredAffinityContext(c, channel, modelName, group); ok {
		setChannelAffinityContext(c, meta)
	}
}

func RecordConfiguredAffinity(c *gin.Context, channelID int) {
	key, ttlSeconds, ok := getChannelAffinityContext(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), configuredAffinityCacheBudget)
	defer cancel()
	if err := configuredAffinityCache().SetWithTTLContext(ctx, key, channelID, time.Duration(ttlSeconds)*time.Second); err != nil {
		common.SysError("could not record channel affinity: " + err.Error())
	}
}
