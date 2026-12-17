package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestChannelRequestOverridePassesHeadersWithoutAffinity(t *testing.T) {
	const modelName = "agent-advoo"
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"prompt_cache_key":"valid-session"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	rule := dto.ChannelRequestOverrideRule{
		ModelRegex: []string{"^agent-advoo$"}, PathRegex: []string{"^/v1/responses$"},
		KeySources: []dto.ChannelRequestOverrideKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
		ValueRegex: "^valid-",
		Parameters: map[string]interface{}{"operations": []map[string]interface{}{
			{"mode": "pass_headers", "value": []string{"Originator", "Session-Id", "User-Agent", "X-Missing"}, "keep_origin": true},
		}},
	}
	base := map[string]interface{}{"operations": []map[string]interface{}{
		{"mode": "set_header", "path": "User-Agent", "value": "channel-user-agent"},
	}}
	merged := ApplyChannelRequestOverrideRules(ctx, modelName, []dto.ChannelRequestOverrideRule{rule}, base)
	info := &relaycommon.RelayInfo{
		RequestHeaders: map[string]string{
			"Originator": "Codex CLI", "Session-Id": "sess-123", "User-Agent": "original-agent",
		},
		ChannelMeta: &relaycommon.ChannelMeta{
			ParamOverride: merged, HeadersOverride: map[string]interface{}{"X-Static": "existing"},
		},
	}
	_, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(`{"model":"agent-advoo"}`), info)
	require.NoError(t, err)
	require.Equal(t, "existing", info.RuntimeHeadersOverride["x-static"])
	require.Equal(t, "Codex CLI", info.RuntimeHeadersOverride["originator"])
	require.Equal(t, "sess-123", info.RuntimeHeadersOverride["session-id"])
	require.Equal(t, "channel-user-agent", info.RuntimeHeadersOverride["user-agent"])
	require.NotContains(t, info.RuntimeHeadersOverride, "x-missing")
	_, found := ctx.Get(ginKeyChannelAffinityLogInfo)
	require.False(t, found)
	require.Equal(t, base, ApplyChannelRequestOverrideRules(ctx, "other-model", []dto.ChannelRequestOverrideRule{rule}, base))

	emptyFirst := rule
	emptyFirst.Parameters = nil
	require.Equal(t, base, ApplyChannelRequestOverrideRules(ctx, modelName, []dto.ChannelRequestOverrideRule{emptyFirst, rule}, base))
}
