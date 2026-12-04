package config

import (
	"errors"
	"fmt"
	"strings"
)

// TokenPrefix marks a relay token carrying region + API id:
// tether1:<region>:<apiId>. Unlike qcs-bridge's secret token this carries no
// key material — the relay URL is not a secret, the pair code is.
const TokenPrefix = "tether1:"

// ParseRelayURL accepts a wss:// URL verbatim, a ws:// URL (loopback/stub
// relays), or a tether1:<region>:<apiId> token expanded to the standard
// API Gateway WebSocket URL.
func ParseRelayURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("empty relay URL: set TETHER_RELAY_URL or pass -relay")
	}
	if strings.HasPrefix(s, TokenPrefix) {
		region, apiID, ok := strings.Cut(strings.TrimPrefix(s, TokenPrefix), ":")
		region, apiID = strings.TrimSpace(region), strings.TrimSpace(apiID)
		if !ok || region == "" || apiID == "" {
			return "", fmt.Errorf("malformed relay token: expected %s<region>:<apiId>", TokenPrefix)
		}
		return fmt.Sprintf("wss://%s.execute-api.%s.amazonaws.com/prod", apiID, region), nil
	}
	if strings.HasPrefix(s, "wss://") || strings.HasPrefix(s, "ws://") {
		return s, nil
	}
	return "", fmt.Errorf("invalid relay URL %q: expected wss://… or %s<region>:<apiId>", s, TokenPrefix)
}

// FormatRelayToken builds the single-value token form of a relay endpoint.
func FormatRelayToken(region, apiID string) string {
	return TokenPrefix + region + ":" + apiID
}
