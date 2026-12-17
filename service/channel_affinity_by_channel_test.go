package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyAffinityMigratesOnlyWhenItsPriorityIsSelected(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "affinity-priority-legacy-binding"
	const route = "/v1/chat/completions"
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, route, nil)
	ctx.Request.Header.Set("Session-Id", t.Name())
	ctx.Set("id", 23)

	for i, id := range []int{2101, 2102} {
		createChannelSelectAutoGroupsChannel(t, db, id, "default", modelName)
		priority := int64(3 - i)
		channel := model.Channel{Id: id}
		channel.SetSetting(dto.ChannelSettings{ChannelAffinity: &dto.ChannelAffinityPolicy{
			Enabled: true, KeySource: "request_header", KeyName: "Session-Id", TTLSeconds: 60,
		}})
		require.NoError(t, db.Model(&channel).Updates(map[string]any{
			"priority": priority, "setting": channel.Setting,
		}).Error)
		require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", id).Update("priority", priority).Error)
	}
	model.InitChannelCache()

	backup, err := model.GetChannelById(2102, false)
	require.NoError(t, err)
	meta, ok := configuredAffinityContext(ctx, backup, modelName, "default")
	require.True(t, ok)
	cache := configuredAffinityCache()
	require.NoError(t, cache.SetWithTTLContext(context.Background(), meta.LegacyCacheKey, backup.Id, time.Minute))

	param := &RetryParam{Ctx: ctx, TokenGroup: "default", ModelName: modelName, RequestPath: route}
	primary, _, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, primary)
	assert.Equal(t, 2101, primary.Id)
	assert.False(t, IsChannelSelectedByAffinity(ctx, primary.Id))

	selectedBackup, _, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, selectedBackup)
	assert.Equal(t, backup.Id, selectedBackup.Id)
	assert.True(t, IsChannelSelectedByAffinity(ctx, backup.Id))
	RecordConfiguredAffinity(ctx, backup.Id)

	bindings, err := cache.GetMany(context.Background(), []string{meta.CacheKey})
	require.NoError(t, err)
	assert.Equal(t, backup.Id, bindings[meta.CacheKey])
}
