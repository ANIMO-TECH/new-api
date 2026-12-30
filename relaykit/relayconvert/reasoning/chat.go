package reasoning

import (
	"strings"

	"github.com/tidwall/gjson"
)

// ResolveChat returns the Responses-compatible settings. An explicit disable
// counts as a supplied effort so parameter overrides can clear stale metadata.
func ResolveChat(topLevel string, raw []byte) (effort, summary string, effortSet bool) {
	effort = strings.TrimSpace(topLevel)
	nested := gjson.ParseBytes(raw)
	if !nested.IsObject() || !gjson.ValidBytes(raw) {
		return effort, "", topLevel != ""
	}
	if nested.Get("enabled").Type == gjson.False {
		return "", "", true
	}
	value := nested.Get("effort")
	effortSet = topLevel != "" || value.Exists()
	if effort == "" && value.Type == gjson.String {
		effort = strings.TrimSpace(value.String())
	}
	if strings.EqualFold(effort, "none") || nested.Get("exclude").Type == gjson.True {
		return effort, "", effortSet
	}
	if value := nested.Get("summary"); value.Type == gjson.String {
		summary = strings.TrimSpace(value.String())
	}
	return effort, summary, effortSet
}
