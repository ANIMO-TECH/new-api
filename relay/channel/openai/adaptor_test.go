package openai

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIResponsesRequestSynchronizesReasoningEffort(t *testing.T) {
	tests := []struct {
		name      string
		model     string
		reasoning *dto.Reasoning
		want      string
	}{
		{"nil reasoning", "gpt-5", nil, ""},
		{"summary only", "gpt-5", &dto.Reasoning{Summary: "auto"}, ""},
		{"explicit none", "gpt-5", &dto.Reasoning{Effort: "none"}, "none"},
		{"suffix overrides effort", "gpt-5-xhigh", &dto.Reasoning{Effort: "low"}, "xhigh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ReasoningEffort: "stale"}
			converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, dto.OpenAIResponsesRequest{
				Model: tt.model, Reasoning: tt.reasoning,
			})
			require.NoError(t, err)
			got, ok := converted.(dto.OpenAIResponsesRequest)
			require.True(t, ok)
			assert.Equal(t, "gpt-5", got.Model)
			assert.Equal(t, tt.want, info.ReasoningEffort)
			if tt.want != "" {
				require.NotNil(t, got.Reasoning)
				assert.Equal(t, tt.want, got.Reasoning.Effort)
			}
		})
	}
}
