package channel

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// withUpstreamAffinityKeyWindow changes only the outgoing prompt cache key.
// The original request body remains available for gateway affinity and retries.
func withUpstreamAffinityKeyWindow(body io.Reader, info *relaycommon.RelayInfo) (io.Reader, io.Closer, error) {
	windowMinutes := int64(info.ChannelSetting.UpstreamAffinityKeyWindowMinutes)
	if windowMinutes <= 0 || body == nil || info.StartTime.IsZero() {
		return body, nil, nil
	}
	switch info.RelayMode {
	case constant.RelayModeChatCompletions, constant.RelayModeResponses, constant.RelayModeResponsesCompact:
	default:
		return body, nil, nil
	}
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
	default:
		return body, nil, nil
	}

	var data []byte
	var err error
	switch original := body.(type) {
	case interface{ Bytes() ([]byte, error) }:
		data, err = original.Bytes()
	case *bytes.Buffer:
		data = original.Bytes()
	default:
		if closer, ok := body.(io.Closer); ok {
			defer closer.Close()
		}
		data, err = io.ReadAll(body)
		body = bytes.NewReader(data)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read body for upstream affinity key rotation: %w", err)
	}
	key := gjson.GetBytes(data, "prompt_cache_key")
	if key.Type != gjson.String || strings.TrimSpace(key.Str) == "" {
		return body, nil, nil
	}

	epochMinute := info.StartTime.Unix() / 60
	windowStart := time.Unix((epochMinute-epochMinute%windowMinutes)*60, 0).UTC()
	outboundKey := fmt.Sprintf("%s:w%d:%s", key.Str, windowMinutes, windowStart.Format("20060102T1504Z"))
	data, err = sjson.SetBytes(data, "prompt_cache_key", outboundKey)
	if err != nil {
		return nil, nil, fmt.Errorf("rotate upstream affinity key: %w", err)
	}
	return relaycommon.NewOutboundJSONBody(data)
}
