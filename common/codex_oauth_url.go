package common

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ValidateCodexOAuthTokenURL allows a complete token endpoint, including an
// internal gateway path and port. An empty value selects the official endpoint.
func ValidateCodexOAuthTokenURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("codex_oauth_token_url must be an absolute HTTP or HTTPS URL")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return fmt.Errorf("codex_oauth_token_url must not contain credentials, a query or a fragment")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("codex_oauth_token_url must use a valid port")
		}
	}
	return nil
}
