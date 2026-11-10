package config

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRedact(t *testing.T) {
	const token = "MTIz.abc.xyz"
	tests := []struct {
		name  string
		value any
		want  string // in the output
		gone  []string
	}{
		{"identify", `{"op":2,"d":{"token":"` + token + `","intents":641}}`, `"token":"[redacted]"`, []string{token}},
		{"voice identify", `{"op":0,"d":{"server_id":"1","token":"f00dbabe","session_id":"s"}}`, `"session_id":"s"`, []string{"f00dbabe"}},
		{"session description", `{"op":4,"d":{"mode":"aead","secret_key":[12,34,56]}}`, `"secret_key":"[redacted]"`, []string{"12,34,56"}},
		{"plain text", "Bot " + token, "Bot [redacted]", []string{token}},
		{"error", errors.New("auth " + token + " rejected"), "auth [redacted] rejected", []string{token}},
		{"error with gateway token", errors.New(`bad payload {"token":"f00dbabe"}`), `"token":"[redacted]"`, []string{"f00dbabe"}},
		{"untouched", `{"op":3,"d":1700}`, `{"op":3,"d":1700}`, nil},
		{"untouched error", errors.New("dial tcp: timeout"), "dial tcp: timeout", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: Redact(token)}))
			log.Info("m", "data", tt.value)
			got := strings.ReplaceAll(buf.String(), `\"`, `"`)
			if !strings.Contains(got, tt.want) {
				t.Errorf("got %s, want it to contain %s", got, tt.want)
			}
			for _, g := range tt.gone {
				if strings.Contains(got, g) {
					t.Errorf("got %s, still holds %s", got, g)
				}
			}
		})
	}
}

func TestRedactKeepsUntouchedAny(t *testing.T) {
	err := errors.New("dial tcp: timeout")
	a := Redact("MTIz.abc.xyz")(nil, slog.Any("data", err))
	if a.Value.Kind() != slog.KindAny || a.Value.Any() != err {
		t.Errorf("got %v (%v), want the original error kept", a.Value, a.Value.Kind())
	}
}

func TestRedactCapsLength(t *testing.T) {
	const token = "MTIz.abc.xyz"
	long := strings.Repeat("é", maxAttr) // 2 bytes a rune, so the cut lands mid-rune
	tests := []struct {
		name  string
		value any
	}{
		{"string", long},
		{"error", errors.New(long)},
		{"token past the cut", strings.Repeat("a", maxAttr) + token},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Redact(token)(nil, slog.Any("data", tt.value)).Value.String()
			if len(got) > maxAttr+40 || !strings.Contains(got, " bytes cut)") {
				t.Errorf("not capped: %d bytes, ends %q", len(got), got[max(0, len(got)-30):])
			}
			if !utf8.ValidString(got) || strings.Contains(got, "MTIz") {
				t.Errorf("bad cut or secret left: ...%q", got[max(0, len(got)-30):])
			}
		})
	}
	if got := Redact(token)(nil, slog.String("data", "short")).Value.String(); got != "short" {
		t.Errorf("short value changed: %q", got)
	}
}
