package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type channelProbeTransport http.HandlerFunc

func (serve channelProbeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	w := httptest.NewRecorder()
	serve(w, r)
	return w.Result(), nil
}

func TestChannelProbeUsesSelectedModelsAndForwardsChatBodyAsResponses(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	user := model.User{Username: "protocol-probe", Status: common.UserStatusEnabled, Group: "default", Setting: `{"accept_unset_model_ratio_model":true}`}
	require.NoError(t, db.Create(&user).Error)
	service.InitHttpClient()
	type requestSnapshot struct {
		Path string
		Auth string
		Body map[string]any
	}
	requests := make(chan requestSnapshot, 3)
	client := service.GetHttpClient()
	require.NotNil(t, client)
	originalTransport := client.Transport
	t.Cleanup(func() { client.Transport = originalTransport })
	client.Transport = channelProbeTransport(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "probe.example", r.URL.Host)
		var body map[string]any
		if err := common.DecodeJson(r.Body, &body); err != nil {
			http.Error(w, "unexpected payload", http.StatusBadRequest)
			return
		}
		requests <- requestSnapshot{Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Body: body}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/responses" {
			fmt.Fprint(w, `{"id":"resp_probe","object":"response","created_at":1700000000,"status":"completed","model":"vendor-terra","output":[{"type":"message","id":"msg_probe","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`)
			return
		}
		fmt.Fprint(w, `{"id":"chatcmpl_probe","object":"chat.completion","created":1700000000,"model":"vendor-chat","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`)
	})

	ch := model.Channel{
		Id: 103, Type: constant.ChannelTypeOpenAI, Name: "local-probe", Key: "synthetic-probe-key", Group: "default",
		BaseURL: common.GetPointer("https://probe.example"), Models: "gpt-4o-mini,gpt-4o",
		ModelMapping:    common.GetPointer(`{"gpt-4o-mini":"vendor-terra","gpt-4o":"vendor-chat"}`),
		TestRequestBody: common.GetPointer(`{"messages":[{"role":"user","content":"synthetic channel probe"}],"prompt_cache_key":"probe-session"}`),
	}
	ch.SetSetting(dto.ChannelSettings{
		ChatToResponses: &dto.ChannelChatToResponses{
			Mode: dto.ChannelChatToResponsesSelected, Models: []string{"gpt-4o-mini"},
		},
		RequestOverrideRules: []dto.ChannelRequestOverrideRule{{
			ModelRegex: []string{"^gpt-4o(-mini)?$"},
			PathRegex:  []string{"^/v1/chat/completions$"},
			KeySources: []dto.ChannelRequestOverrideKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
			ValueRegex: "^probe-session$",
			Parameters: map[string]interface{}{
				"temperature": 0.25,
				"reasoning":   map[string]any{"enabled": true, "effort": "xhigh"},
			},
		}},
	})
	var outboundEffort string
	for _, tc := range []struct {
		model, endpoint, vendor string
	}{
		{"gpt-4o-mini", "/v1/responses", "vendor-terra"},
		{"gpt-4o", "/v1/chat/completions", "vendor-chat"},
	} {
		result := testChannel(context.Background(), &ch, user.Id, tc.model, "", false)
		require.NoError(t, result.localErr)
		require.Nil(t, result.newAPIError)
		select {
		case req := <-requests:
			assert.Equal(t, tc.endpoint, req.Path)
			assert.Equal(t, "Bearer synthetic-probe-key", req.Auth)
			assert.Equal(t, tc.vendor, req.Body["model"])
			assert.Equal(t, 0.25, req.Body["temperature"])
			if tc.endpoint == "/v1/responses" {
				assert.NotContains(t, req.Body, "messages")
				assert.Contains(t, req.Body, "input")
				reasoning, ok := req.Body["reasoning"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{"effort": "xhigh"}, reasoning)
				outboundEffort, ok = reasoning["effort"].(string)
				require.True(t, ok)
			} else {
				assert.Contains(t, req.Body, "messages")
			}
		default:
			require.FailNow(t, "probe did not call the pinned channel")
		}
	}
	var logs []model.Log
	require.NoError(t, db.Where("channel_id = ?", ch.Id).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Equal(t, "gpt-4o-mini", logs[0].ModelName)
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
	assert.Equal(t, outboundEffort, other["reasoning_effort"])
	assert.Equal(t, "gpt-4o", logs[1].ModelName)
}
