package controller

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func affinityConfigTestChannel(id int, tag string, priority int64, enabled bool) model.Channel {
	channel := model.Channel{
		Id: id, Name: tag, Key: "test", Tag: &tag, Type: 1, Status: common.ChannelStatusEnabled,
		Group: "default", Models: "agent-advoo", Priority: &priority,
	}
	channel.SetSetting(dto.ChannelSettings{ChannelAffinity: &dto.ChannelAffinityPolicy{
		Enabled: enabled, KeySource: "request_header", KeyName: "Session-Id", TTLSeconds: 60,
	}})
	return channel
}

func TestChannelAffinityAllowsTagPriorityEditAndUpdatesAbilities(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	a := affinityConfigTestChannel(610, "pool-a", 30, true)
	b := affinityConfigTestChannel(611, "pool-b", 30, true)
	require.NoError(t, model.BatchInsertChannels([]model.Channel{a, b}))
	require.NoError(t, model.EditChannelByTag("pool-b", nil, nil, nil, nil, common.GetPointer(int64(20)), nil, nil, nil))
	var saved model.Channel
	require.NoError(t, db.First(&saved, b.Id).Error)
	require.EqualValues(t, 20, saved.GetPriority())
	var ability model.Ability
	require.NoError(t, db.Where("channel_id = ?", b.Id).Take(&ability).Error)
	require.EqualValues(t, 20, *ability.Priority)
}

func TestChannelAffinityAllowsConcurrentEnablesAtDifferentPriorities(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	a := affinityConfigTestChannel(610, "pool-a", 30, false)
	b := affinityConfigTestChannel(611, "pool-b", 20, false)
	require.NoError(t, model.BatchInsertChannels([]model.Channel{a, b}))
	var ready sync.WaitGroup
	ready.Add(2)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, channel := range []model.Channel{a, b} {
		go func(ch model.Channel) {
			policy := ch.GetSetting().ChannelAffinity
			policy.Enabled = true
			ch.SetSetting(dto.ChannelSettings{ChannelAffinity: policy})
			ready.Done()
			<-start
			results <- ch.Update()
		}(channel)
	}
	ready.Wait()
	close(start)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	for _, channel := range []model.Channel{a, b} {
		var saved model.Channel
		require.NoError(t, db.First(&saved, channel.Id).Error)
		require.True(t, saved.GetSetting().ChannelAffinity.Enabled)
	}
}

func TestMigrateChannelRequestOverrideRulesPreservesSettingsAndRemovesGlobalOptions(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	data := `[{"name":"advoo","model_regex":["^agent-advoo$"],"path_regex":["^/v1/responses$"],"key_sources":[{"type":"gjson","path":"prompt_cache_key"}],"param_override_template":{"operations":[{"mode":"pass_headers","value":["User-Agent","X-Client-Request-Id"],"keep_origin":true}]}}]`
	require.NoError(t, db.Create(&model.Option{Key: "channel_affinity_setting.rules", Value: data}).Error)
	channel := affinityConfigTestChannel(610, "pool-a", 30, true)
	settings := `{"unknown":"kept","channel_affinity":{"enabled":true,"ttl_seconds":60,"key_source":"request_header","key_name":"Session-Id"}}`
	channel.Setting = &settings
	require.NoError(t, channel.Insert())

	require.NoError(t, model.MigrateChannelRequestOverrideRules())
	require.NoError(t, model.MigrateChannelRequestOverrideRules())

	var saved model.Channel
	require.NoError(t, db.First(&saved, channel.Id).Error)
	require.Contains(t, *saved.Setting, `"unknown":"kept"`)
	require.True(t, saved.GetSetting().ChannelAffinity.Enabled)
	rules := saved.GetSetting().RequestOverrideRules
	require.Len(t, rules, 1)
	require.Equal(t, []string{"^agent-advoo$"}, rules[0].ModelRegex)
	require.Equal(t, []string{"^/v1/responses$"}, rules[0].PathRegex)
	require.Equal(t, "prompt_cache_key", rules[0].KeySources[0].Path)
	require.Contains(t, *saved.Setting, "X-Client-Request-Id")
	var count int64
	require.NoError(t, db.Model(&model.Option{}).Where("\"key\" LIKE ?", "channel_affinity_setting.%").Count(&count).Error)
	require.Zero(t, count)
}

func TestChannelAffinityAllowsUpstreamModelSyncAcrossPriorities(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	a := affinityConfigTestChannel(610, "pool-a", 30, true)
	b := affinityConfigTestChannel(611, "pool-b", 20, true)
	b.Models = "another-model"
	require.NoError(t, model.BatchInsertChannels([]model.Channel{a, b}))
	b.Models = "another-model,agent-advoo"
	settings := dto.ChannelOtherSettings{UpstreamModelUpdateAutoSyncEnabled: true}
	require.NoError(t, updateChannelUpstreamModelSettings(&b, settings, true))

	var saved model.Channel
	require.NoError(t, db.First(&saved, b.Id).Error)
	require.Equal(t, "another-model,agent-advoo", saved.Models)
	var models []string
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", b.Id).Pluck("model", &models).Error)
	require.ElementsMatch(t, []string{"another-model", "agent-advoo"}, models)
}

func TestChannelAffinitySkipsDatabaseQueriesForUnconfiguredRoute(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	memCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = memCache })
	channel := affinityConfigTestChannel(610, "pool-a", 30, false)
	require.NoError(t, channel.Insert())
	model.InitChannelCache()

	var queries int
	require.NoError(t, db.Callback().Query().Before("gorm:query").
		Register("test:count_affinity_routing_queries", func(*gorm.DB) { queries++ }))
	result, err := model.GetConfiguredAffinityCandidates("default", "agent-advoo", "/v1/responses", 30)
	require.NoError(t, err)
	require.Empty(t, result)
	require.Zero(t, queries)
}
