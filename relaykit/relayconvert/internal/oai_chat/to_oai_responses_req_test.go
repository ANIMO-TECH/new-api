package oaichat

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsRequestToResponsesRequestInstructionsAndTools(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(1),
		Messages: []dto.Message{
			{Role: "system", Content: "system rules"},
			{Role: "developer", Content: "developer rules"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "look"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			}},
			assistantMessageWithTool("partial text", "call_1", "lookup", `{"q":"x"}`),
			{Role: "tool", ToolCallId: "call_1", Content: "tool result"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(req)
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	assert.Equal(t, `"system rules\n\ndeveloper rules"`, string(got.Instructions))
	assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.1.type").String())
	assert.Equal(t, "function_call", gjson.GetBytes(got.Input, "2.type").String())
	assert.Equal(t, "call_1", gjson.GetBytes(got.Input, "2.call_id").String())
	assert.Equal(t, "function_call_output", gjson.GetBytes(got.Input, "3.type").String())
}

func TestChatCompletionsRequestToResponsesRequestPreservesQwenThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget json.RawMessage
		want   int64
	}{
		{name: "positive budget", budget: json.RawMessage(`128`), want: 128},
		{name: "zero budget", budget: json.RawMessage(`0`), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.GeneralOpenAIRequest{
				Model:          "qwen-plus",
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
				Messages: []dto.Message{
					{Role: "user", Content: "hello"},
				},
			}

			got, err := ChatCompletionsRequestToResponsesRequest(req)
			require.NoError(t, err)
			assert.Equal(t, tt.budget, got.ThinkingBudget)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)

			assert.True(t, gjson.GetBytes(encoded, "enable_thinking").Bool())
			value := gjson.GetBytes(encoded, "thinking_budget")
			assert.True(t, value.Exists())
			assert.Equal(t, tt.want, value.Int())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesPromptCacheSettings(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model:                "gpt-test",
		Messages:             []dto.Message{{Role: "user", Content: "hello"}},
		PromptCacheKey:       "session-123",
		PromptCacheRetention: json.RawMessage(`"24h"`),
	}

	got, err := ChatCompletionsRequestToResponsesRequest(req)
	require.NoError(t, err)
	assert.JSONEq(t, `"session-123"`, string(got.PromptCacheKey))
	assert.JSONEq(t, `"24h"`, string(got.PromptCacheRetention))
}

func TestChatCompletionsRequestToResponsesRequestDoesNotAddReasoningSummary(t *testing.T) {
	got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
		Model:           "gpt-test",
		ReasoningEffort: "medium",
		Messages:        []dto.Message{{Role: "user", Content: "hello"}},
	})
	require.NoError(t, err)
	require.NotNil(t, got.Reasoning)
	assert.Equal(t, "medium", got.Reasoning.Effort)
	assert.Empty(t, got.Reasoning.Summary)

	encoded, err := kitutil.Marshal(got)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(encoded, "reasoning.summary").Exists())
}

func TestChatCompletionsRequestToResponsesRequestReasoning(t *testing.T) {
	tests := []struct {
		name, effort, nested, want string
	}{
		{"absent", "", "", ""},
		{"no effort or summary", " ", `{"enabled":true,"max_tokens":256,"summary":" "}`, ""},
		{"nested effort", "", `{"enabled":true,"effort":"xhigh"}`, `{"effort":"xhigh"}`},
		{"top level wins", " high ", `{"effort":"low","summary":" detailed "}`, `{"effort":"high","summary":"detailed"}`},
		{"blank top level", " ", `{"effort":" low "}`, `{"effort":"low"}`},
		{"disabled", "high", `{"enabled":false,"effort":"xhigh","summary":"auto"}`, ""},
		{"disabled summary only", "", `{"enabled":false,"summary":"auto"}`, ""},
		{"excluded", "", `{"exclude":true,"effort":"high","summary":"auto","max_tokens":256}`, `{"effort":"high"}`},
		{"excluded summary only", "", `{"exclude":true,"summary":"auto"}`, ""},
		{"none", " none ", `{"effort":"high","summary":"auto"}`, `{"effort":"none"}`},
		{"nested none", "", `{"effort":" NONE ","summary":"auto"}`, `{"effort":"NONE"}`},
		{"summary only", "", `{"summary":" concise "}`, `{"summary":"concise"}`},
		{"explicit summary", "", `{"enabled":true,"effort":"high","summary":"auto","exclude":false,"max_tokens":100}`, `{"effort":"high","summary":"auto"}`},
		{"invalid flags", "", `{"enabled":"false","exclude":"true","effort":"high","summary":"auto"}`, `{"effort":"high","summary":"auto"}`},
		{"invalid effort", "", `{"effort":123,"summary":"auto"}`, `{"summary":"auto"}`},
		{"invalid summary", "", `{"effort":"high","summary":123}`, `{"effort":"high"}`},
		{"malformed object", "low", `{"enabled":false,`, `{"effort":"low"}`},
		{"non-object", "low", `[{"enabled":false}]`, `{"effort":"low"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
				Model: "gpt-test", Messages: []dto.Message{{Role: "user", Content: "hello"}},
				ReasoningEffort: tt.effort, Reasoning: json.RawMessage(tt.nested),
			})
			require.NoError(t, err)
			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)
			assert.False(t, gjson.GetBytes(encoded, "reasoning_effort").Exists())
			value := gjson.GetBytes(encoded, "reasoning")
			if tt.want == "" {
				assert.Nil(t, got.Reasoning)
				assert.False(t, value.Exists())
				return
			}
			assert.JSONEq(t, tt.want, value.Raw)
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestRejectsMultipleChoices(t *testing.T) {
	_, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(2),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n>1")
}

func TestChatCompletionsRequestToResponsesRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequency     *float64
		frequencyWant json.RawMessage
		presence      *float64
		presenceWant  json.RawMessage
	}{
		{
			name:          "positive values",
			frequency:     lo.ToPtr(0.5),
			frequencyWant: json.RawMessage(`0.5`),
			presence:      lo.ToPtr(1.5),
			presenceWant:  json.RawMessage(`1.5`),
		},
		{
			name:          "explicit zero values",
			frequency:     lo.ToPtr(0.0),
			frequencyWant: json.RawMessage(`0`),
			presence:      lo.ToPtr(0.0),
			presenceWant:  json.RawMessage(`0`),
		},
		{
			name:      "unset stays nil",
			frequency: nil,
			presence:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
				Model:            "gpt-test",
				Messages:         []dto.Message{{Role: "user", Content: "hello"}},
				FrequencyPenalty: tt.frequency,
				PresencePenalty:  tt.presence,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func assistantMessageWithTool(content string, id string, name string, args string) dto.Message {
	msg := dto.Message{Role: "assistant", Content: content}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   id,
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      name,
				Arguments: args,
			},
		},
	})
	return msg
}
