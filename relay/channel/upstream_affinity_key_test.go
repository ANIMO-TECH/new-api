package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamAffinityKeyWindows(t *testing.T) {
	const original = `{"prompt_cache_key":"session","input":"example"}`
	cases := []struct {
		name    string
		minutes int
		at      string
		payload string
		format  types.RelayFormat
		wantKey string
	}{
		{"disabled", 0, "2026-12-17T10:59:59Z", original, types.RelayFormatOpenAIResponses, "session"},
		{"same UTC window", 60, "2026-12-17T18:59:59+08:00", original, types.RelayFormatOpenAIResponses, "session:w60:20261217T1000Z"},
		{"next UTC window", 60, "2026-12-17T19:00:00+08:00", original, types.RelayFormatOpenAIResponses, "session:w60:20261217T1100Z"},
		{"odd window crosses midnight", 70, "1970-01-02T00:29:59Z", original, types.RelayFormatOpenAIResponses, "session:w70:19700101T2320Z"},
		{"odd window switches after midnight", 70, "1970-01-02T00:30:00Z", original, types.RelayFormatOpenAIResponses, "session:w70:19700102T0030Z"},
		{"absent key stays absent", 60, "2026-12-17T10:59:59Z", `{"input":"example"}`, types.RelayFormatOpenAIResponses, ""},
		{"other upstream format", 60, "2026-12-17T10:59:59Z", original, types.RelayFormatClaude, "session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, err := time.Parse(time.RFC3339, tc.at)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{
				StartTime:               start,
				RelayMode:               constant.RelayModeResponses,
				FinalRequestRelayFormat: tc.format,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelSetting: dto.ChannelSettings{UpstreamAffinityKeyWindowMinutes: tc.minutes},
				},
			}
			body, closer, err := withUpstreamAffinityKeyWindow(strings.NewReader(tc.payload), info)
			require.NoError(t, err)
			if closer != nil {
				t.Cleanup(func() { require.NoError(t, closer.Close()) })
			}
			got, err := io.ReadAll(body)
			require.NoError(t, err)
			want := tc.payload
			if tc.wantKey != "" {
				want = strings.Replace(want, `"session"`, `"`+tc.wantKey+`"`, 1)
			}
			assert.Equal(t, want, string(got))
		})
	}
}

type affinityWindowTestAdaptor struct {
	Adaptor
	endpoint string
}

func (a affinityWindowTestAdaptor) GetRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.endpoint, nil
}

func (affinityWindowTestAdaptor) SetupRequestHeader(_ *gin.Context, header *http.Header, _ *relaycommon.RelayInfo) error {
	header.Set("Content-Type", "application/json")
	return nil
}

func TestDoApiRequestRotatesOnlyOutboundKey(t *testing.T) {
	service.InitHttpClient()
	type receivedRequest struct {
		body          string
		contentLength int64
		err           error
	}
	received := make(chan receivedRequest, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		received <- receivedRequest{string(body), r.ContentLength, err}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)

	const original = `{"prompt_cache_key":"session","messages":[],"max_tokens":20}`
	const rotated = `{"prompt_cache_key":"session:w60:20261217T1000Z","messages":[],"max_tokens":20}`
	incoming := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(original))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = incoming
	info := &relaycommon.RelayInfo{
		StartTime:   time.Date(2026, 12, 17, 10, 59, 59, 0, time.UTC),
		RelayMode:   constant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{UpstreamAffinityKeyWindowMinutes: 60},
		},
	}
	adaptor := affinityWindowTestAdaptor{endpoint: upstream.URL}
	body, closer, err := relaycommon.NewOutboundJSONBody([]byte(original))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closer.Close()) })

	for range 2 {
		res, err := DoApiRequest(adaptor, ctx, info, body)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		outbound := <-received
		require.NoError(t, outbound.err)
		assert.Equal(t, rotated, outbound.body)
		assert.EqualValues(t, len(rotated), outbound.contentLength)
	}
	reader, err := body.NewReader()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, original, string(raw))
}
