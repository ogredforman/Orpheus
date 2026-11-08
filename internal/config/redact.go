package config

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

// secretField matches a JSON "token" or "secret_key" field and its value, as in the gateway
// payloads disgo logs at Debug: Identify/Resume carry the bot token, the voice gateway's
// identify/resume a voice session token and its session description the encryption key.
var secretField = regexp.MustCompile(`("(?:token|secret_key)"\s*:\s*)("(?:[^"\\]|\\.)*"|\[[^\]]*\])`)

// Redact returns a slog ReplaceAttr that removes token and gateway payload secrets from every
// attribute, so no log level or destination ever holds them (SPEC §9 Secrets).
func Redact(token Secret) func(groups []string, a slog.Attr) slog.Attr {
	t := token.Reveal()
	return func(_ []string, a slog.Attr) slog.Attr {
		var s string
		switch a.Value.Kind() {
		case slog.KindString:
			s = a.Value.String()
		case slog.KindAny: // errors and Stringers: only rewritten when they hold the token
			if t == "" {
				return a
			}
			if s = fmt.Sprint(a.Value.Any()); !strings.Contains(s, t) {
				return a
			}
		default:
			return a
		}
		r := secretField.ReplaceAllString(s, `${1}"`+redacted+`"`)
		if t != "" {
			r = strings.ReplaceAll(r, t, redacted)
		}
		if r != s || a.Value.Kind() == slog.KindAny {
			a.Value = slog.StringValue(r)
		}
		return a
	}
}
