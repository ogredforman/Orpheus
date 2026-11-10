package config

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"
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
		case slog.KindAny: // errors and Stringers: only rewritten when they hold a secret
			s = fmt.Sprint(a.Value.Any())
		default:
			return a
		}
		r := secretField.ReplaceAllString(s, `${1}"`+redacted+`"`)
		if t != "" {
			r = strings.ReplaceAll(r, t, redacted)
		}
		r = capLen(r)
		if r != s {
			a.Value = slog.StringValue(r)
		}
		return a
	}
}

// maxAttr caps one logged value, so a huge payload in an error (disgo puts whole GUILD_CREATE
// events in some) can't fill the disk (PLAN 3.19).
const maxAttr = 2048

// capLen cuts s to maxAttr bytes on a rune boundary, saying how much was cut. It runs after
// redaction, so a cut can't leave part of a secret behind.
func capLen(s string) string {
	if len(s) <= maxAttr {
		return s
	}
	n := maxAttr
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return fmt.Sprintf("%s…(%d bytes cut)", s[:n], len(s)-n)
}
