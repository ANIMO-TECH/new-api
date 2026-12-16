package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrateLegacyChannelResponsesPreservesEffectiveModels(t *testing.T) {
	db := useFrontendOptionMigrationDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}))
	policy := Option{Key: legacyChannelResponsesOption, Value: `{"enabled":true,"channel_ids":[100,103,104],"model_patterns":["^agent-advoo$","^gpt-.*$","["]}`}
	require.NoError(t, db.Create(&policy).Error)
	channels := []Channel{
		{Id: 100, Models: "agent-advoo,native-chat", Setting: common.GetPointer(`{"http_protocol":"http1","custom":true}`)},
		{Id: 103, Models: "agent-advoo", Setting: common.GetPointer(`{"chat_completions_to_responses":{"mode":"off"}}`)},
		{Id: 104, Models: "native-chat"},
		{Id: 105, Models: "gpt-else"},
	}
	require.NoError(t, db.Create(&channels).Error)

	require.NoError(t, migrateLegacyChannelResponses(db))
	var channel Channel
	require.NoError(t, db.First(&channel, 100).Error)
	require.NotNil(t, channel.Setting)
	assert.JSONEq(t, `{"http_protocol":"http1","custom":true,"chat_completions_to_responses":{"mode":"selected","models":["agent-advoo"]}}`, *channel.Setting)
	channel = Channel{}
	require.NoError(t, db.First(&channel, 103).Error)
	assert.Equal(t, dto.ChannelChatToResponsesOff, channel.GetSetting().ChatToResponses.Mode)
	for _, id := range []int{104, 105} {
		var untouched Channel
		require.NoError(t, db.First(&untouched, id).Error)
		assert.Nil(t, untouched.GetSetting().ChatToResponses)
	}
	assert.Equal(t, policy.Value, requireOptionValue(t, db, legacyChannelResponsesOption))

	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 100).Update("setting", `{"http_protocol":"http1"}`).Error)
	require.NoError(t, migrateLegacyChannelResponses(db))
	channel = Channel{}
	require.NoError(t, db.First(&channel, 100).Error)
	assert.Nil(t, channel.GetSetting().ChatToResponses)
}

func TestChannelResponsesSelectionUsesAdvertisedNames(t *testing.T) {
	ch := Channel{Models: "agent-advoo,native-chat"}
	for _, tc := range []struct {
		mode   string
		models []string
		valid  bool
	}{
		{dto.ChannelChatToResponsesOff, nil, true},
		{dto.ChannelChatToResponsesAll, nil, true},
		{dto.ChannelChatToResponsesSelected, []string{"agent-advoo"}, true},
		{dto.ChannelChatToResponsesSelected, nil, false},
		{dto.ChannelChatToResponsesSelected, []string{"gpt-6.1-terra"}, false},
	} {
		ch.SetSetting(dto.ChannelSettings{ChatToResponses: &dto.ChannelChatToResponses{Mode: tc.mode, Models: tc.models}})
		if tc.valid {
			assert.NoError(t, ch.ValidateSettings())
		} else {
			assert.Error(t, ch.ValidateSettings())
		}
	}
}
