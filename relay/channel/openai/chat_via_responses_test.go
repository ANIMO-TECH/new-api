package openai

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newResponsesChatTestContext(t *testing.T, body string, isStream bool) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(common.RequestIdKey, "responses-test")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
		IsStream:           isStream,
		RelayFormat:        types.RelayFormatOpenAI,
		ShouldIncludeUsage: true,
		DisablePing:        true,
	}
	return c, recorder, resp, info
}

func TestOaiResponsesToChatHandlerPreservesReasoning(t *testing.T) {
	body := `{"id":"resp_1","object":"response","model":"gpt-test","status":"completed",
		"output":[{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Use lookup."}]},
			{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"}],
		"usage":{"input_tokens":5,"output_tokens":8,"output_tokens_details":{"reasoning_tokens":6},"total_tokens":13}}`
	c, recorder, resp, info := newResponsesChatTestContext(t, body, false)
	resp.Header.Set("Content-Type", "application/json")
	usage, apiErr := OaiResponsesToChatHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 6, usage.CompletionTokenDetails.ReasoningTokens)
	assert.Equal(t, 8, usage.CompletionTokens)
	assert.Equal(t, 13, usage.TotalTokens)

	wire := gjson.ParseBytes(recorder.Body.Bytes())
	assert.Equal(t, "Use lookup.", wire.Get("choices.0.message.reasoning_content").String())
	assert.Empty(t, wire.Get("choices.0.message.content").String())
	assert.Equal(t, "lookup", wire.Get("choices.0.message.tool_calls.0.function.name").String())
	assert.Equal(t, "tool_calls", wire.Get("choices.0.finish_reason").String())
	assert.EqualValues(t, 6, wire.Get("usage.completion_tokens_details.reasoning_tokens").Int())
	assert.EqualValues(t, 8, wire.Get("usage.completion_tokens").Int())
	assert.EqualValues(t, 13, wire.Get("usage.total_tokens").Int())
}

func TestOaiResponsesToChatStreamHandlerConvertsSSEOrderAndUsage(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-test","created_at":1710000000}}`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Use lookup."}`,
		`data: {"type":"response.output_text.delta","delta":"hello"}`,
		`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup"}}`,
		`data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"{\"q\":\"x\"}"}`,
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"Use lookup."}]}],"usage":{"input_tokens":2,"output_tokens":3,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newResponsesChatTestContext(t, body, true)

	usage, err := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 2, usage.PromptTokens)
	assert.Equal(t, 3, usage.CompletionTokens)
	assert.Equal(t, 5, usage.TotalTokens)
	assert.Equal(t, 1, usage.CompletionTokenDetails.ReasoningTokens)

	got := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(got, "Use lookup."))
	var wireUsage gjson.Result
	for _, line := range strings.Split(got, "\n") {
		if value := gjson.Get(strings.TrimPrefix(line, "data: "), "usage"); value.IsObject() {
			wireUsage = value
		}
	}
	assert.EqualValues(t, 1, wireUsage.Get("completion_tokens_details.reasoning_tokens").Int())
	assert.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	requireOrderedSubstrings(t, got,
		`"role":"assistant"`,
		`"reasoning_content":"Use lookup."`,
		`"content":"hello"`,
		`"name":"lookup"`,
		`"arguments":"{\"q\":\"x\"}"`,
		`"finish_reason":"tool_calls"`,
		`"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5`,
		`data: [DONE]`,
	)
}

func TestOaiResponsesToChatStreamHandlerConvertsClaudeSSETerminalsAndUsage(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-test","created_at":1710000000}}`,
		`data: {"type":"response.output_text.delta","delta":"hello"}`,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
	info.RelayFormat = types.RelayFormatClaude

	usage, err := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 2, usage.PromptTokens)
	assert.Equal(t, 3, usage.CompletionTokens)
	assert.Equal(t, 5, usage.TotalTokens)

	got := recorder.Body.String()
	assert.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	assert.Equal(t, 1, strings.Count(got, "event: message_start\n"))
	assert.Equal(t, 1, strings.Count(got, "event: content_block_stop\n"))
	assert.Equal(t, 1, strings.Count(got, "event: message_delta\n"))
	assert.Equal(t, 1, strings.Count(got, "event: message_stop\n"))

	messageDeltaFrame := ""
	for _, frame := range strings.Split(got, "\n\n") {
		if strings.HasPrefix(frame, "event: message_delta\n") {
			messageDeltaFrame = frame
			break
		}
	}
	require.NotEmpty(t, messageDeltaFrame)
	assert.Contains(t, messageDeltaFrame, `"type":"message_delta"`)
	assert.Contains(t, messageDeltaFrame, `"stop_reason":"end_turn"`)
	assert.Contains(t, messageDeltaFrame, `"input_tokens":2`)
	assert.Contains(t, messageDeltaFrame, `"output_tokens":3`)
	requireOrderedSubstrings(t, got,
		"event: message_start\n",
		"event: content_block_stop\n",
		"event: message_delta\n",
		"event: message_stop\n",
	)
}

func TestOaiResponsesToChatBufferedStreamHandlerReturnsJSONFromSSE(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	const finalItems = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"final text"}]},` +
		`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":"{\"q\":\"x\"}"}`
	for _, tt := range []struct {
		name, output, text, reasoning string
	}{
		{"empty output", `[]`, "buffered text", "buffered summary"},
		{"partial output", `[` + finalItems + `]`, "final text", "buffered summary"},
		{"complete output", `[{"type":"reasoning","summary":[{"type":"summary_text","text":"final summary"}]},` + finalItems + `]`, "final text", "final summary"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := strings.Join([]string{
				`data: {"type":"response.reasoning_summary_text.delta","delta":"buffered summary"}`,
				`data: {"type":"response.output_text.delta","delta":"buffered text"}`,
				`data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup"}}`,
				`data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"q\":\"x\"}"}`,
				`data: {"type":"response.done","response":{"model":"gpt-test","status":"completed","output":` + tt.output + `,"usage":{"input_tokens":1,"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":3}}}`,
				`data: [DONE]`,
				``,
			}, "\n")
			c, recorder, resp, info := newResponsesChatTestContext(t, body, false)
			usage, err := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 1, usage.CompletionTokenDetails.ReasoningTokens)
			assert.Equal(t, 2, usage.CompletionTokens)
			assert.Equal(t, 3, usage.TotalTokens)

			require.True(t, gjson.ValidBytes(recorder.Body.Bytes()))
			wire := gjson.ParseBytes(recorder.Body.Bytes())
			assert.Equal(t, "chat.completion", wire.Get("object").String())
			assert.Equal(t, tt.reasoning, wire.Get("choices.0.message.reasoning_content").String())
			assert.Equal(t, tt.text, wire.Get("choices.0.message.content").String())
			assert.Equal(t, "tool_calls", wire.Get("choices.0.finish_reason").String())
			calls := wire.Get("choices.0.message.tool_calls").Array()
			require.Len(t, calls, 1)
			assert.Equal(t, "lookup", calls[0].Get("function.name").String())
			assert.Equal(t, `{"q":"x"}`, calls[0].Get("function.arguments").String())
			assert.EqualValues(t, 1, wire.Get("usage.completion_tokens_details.reasoning_tokens").Int())
			assert.EqualValues(t, 2, wire.Get("usage.completion_tokens").Int())
			assert.EqualValues(t, 3, wire.Get("usage.total_tokens").Int())
		})
	}
}

func TestOaiResponsesToChatStreamHandlerRejectsInvalidSettlement(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	tests := []struct {
		name string
		body string
	}{
		{
			name: "top-level error event",
			body: `data: {"type":"error","code":"server_error","message":"upstream overloaded"}

`,
		},
		{
			name: "missing terminal event",
			body: `data: {"type":"response.created","response":{"id":"resp_1"}}

data: [DONE]

`,
		},
		{
			name: "terminal event missing usage",
			body: `data: {"type":"response.completed","response":{"status":"completed"}}

`,
		},
		{
			name: "zero output tokens",
			body: `data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":0,"total_tokens":2}}}

`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, resp, info := newResponsesChatTestContext(t, tt.body, true)
			usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)

			require.Nil(t, usage)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeChannelInvalidResponse, apiErr.GetErrorCode())
			assert.True(t, types.IsChannelError(apiErr))
		})
	}
}

func TestOaiResponsesToChatStreamHandlerAllowsClientCancelWithoutSettlement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reader, writer := io.Pipe()
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})

	c, _, resp, info := newResponsesChatTestContext(t, "", true)
	c.Request = c.Request.WithContext(ctx)
	resp.Body = reader

	type result struct {
		usage  *dto.Usage
		apiErr *types.NewAPIError
	}
	done := make(chan result, 1)
	go func() {
		usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
		done <- result{usage: usage, apiErr: apiErr}
	}()

	_, err := fmt.Fprintln(writer, `data: {"type":"response.created","response":{"id":"resp_1"}}`)
	require.NoError(t, err)
	cancel()

	select {
	case got := <-done:
		require.NotNil(t, got.usage)
		assert.Zero(t, got.usage.TotalTokens)
		assert.Nil(t, got.apiErr)
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after client cancellation")
	}

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason)
}

func TestOaiResponsesToChatBufferedStreamHandlerRejectsMissingTerminal(t *testing.T) {
	c, _, resp, info := newResponsesChatTestContext(t, `data: {"type":"response.output_text.delta","delta":"partial"}

`, false)

	usage, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)

	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelInvalidResponse, apiErr.GetErrorCode())
}

func TestOaiChatToResponsesStreamHandlerConvertsSSEOrderAndUsage(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":\"x\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	usage, err := OaiChatToResponsesStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 2, usage.PromptTokens)
	require.Equal(t, 3, usage.CompletionTokens)
	require.Equal(t, 5, usage.TotalTokens)

	got := recorder.Body.String()
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	require.Contains(t, got, `event: response.created`)
	require.Contains(t, got, `event: response.output_text.delta`)
	require.Contains(t, got, `"delta":"hello"`)
	require.Contains(t, got, `event: response.function_call_arguments.delta`)
	require.Contains(t, got, `"delta":"{\"q\":\"x\"}"`)
	require.Contains(t, got, `event: response.completed`)
	require.Contains(t, got, `"input_tokens":2`)
	require.Contains(t, got, `"output_tokens":3`)
	requireOrderedSubstrings(t, got,
		`event: response.created`,
		`event: response.output_item.added`,
		`event: response.output_text.delta`,
		`event: response.output_item.added`,
		`event: response.function_call_arguments.delta`,
		`event: response.output_text.done`,
		`event: response.function_call_arguments.done`,
		`event: response.completed`,
	)
}

func requireOrderedSubstrings(t *testing.T, s string, parts ...string) {
	t.Helper()

	offset := 0
	for _, part := range parts {
		idx := strings.Index(s[offset:], part)
		require.NotEqualf(t, -1, idx, "missing %q after byte offset %d", part, offset)
		offset += idx + len(part)
	}
}
