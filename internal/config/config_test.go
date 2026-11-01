package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    map[string]string
		wantErr string
	}{
		{"empty", "", map[string]string{}, ""},
		{"comments and blanks", "# hi\n\n  # indented\nA=1\n", map[string]string{"A": "1"}, ""},
		{"spaces around equals", "  A =  x y  \n", map[string]string{"A": "x y"}, ""},
		{"double quotes", `A=" padded "`, map[string]string{"A": " padded "}, ""},
		{"single quotes", `A='it"s'`, map[string]string{"A": `it"s`}, ""},
		{"equals in value", "A=b=c", map[string]string{"A": "b=c"}, ""},
		{"hash in value", "A=x#y # z", map[string]string{"A": "x#y # z"}, ""},
		{"empty value", "A=", map[string]string{"A": ""}, ""},
		{"later wins", "A=1\nA=2", map[string]string{"A": "2"}, ""},
		{"utf-8 bom", "\ufeffA=1", map[string]string{"A": "1"}, ""},
		{"crlf", "A=1\r\nB=2\r\n", map[string]string{"A": "1", "B": "2"}, ""},
		{"no equals", "A=1\nsecret-token-value", nil, "line 2"},
		{"empty key", "=v", nil, "line 1"},
		{"space in key", "A B=v", nil, "line 1"},
		{"unterminated quote", `A="secret-token-value`, nil, "line 1: a quoted value"},
		{"lone quote", `A="`, nil, "line 1: a quoted value"},
		{"mismatched quotes", `A="x'`, nil, "line 1: a quoted value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parse(strings.NewReader(tt.in))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "secret-token-value") {
					t.Fatalf("error leaks line content: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

var keys = []string{"DISCORD_TOKEN", "ORPHEUS_LASTFM_KEY", "ORPHEUS_DATA_DIR", "ORPHEUS_TOOLS_DIR", "ORPHEUS_LOG_LEVEL"}

// clearEnv blanks every config key for the test; Load treats empty as unset.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range keys {
		t.Setenv(k, "")
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "orpheus.env")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.env"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token != "" || cfg.LastFMKey != "" || cfg.DataDir != "data" ||
		cfg.ToolsDir != filepath.Join("data", "tools") || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("defaults = %#v / %q %q", cfg, cfg.DataDir, cfg.ToolsDir)
	}
}

func TestLoadPrecedence(t *testing.T) {
	clearEnv(t)
	p := writeFile(t, "DISCORD_TOKEN=file-token\nORPHEUS_DATA_DIR=/srv/file\nORPHEUS_LOG_LEVEL=debug\nORPHEUS_LASTFM_KEY='file key'\n")
	t.Setenv("DISCORD_TOKEN", "env-token")
	t.Setenv("ORPHEUS_DATA_DIR", "/srv/env")

	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Token.Reveal() != "env-token" {
		t.Errorf("token = %q, want env value", cfg.Token.Reveal())
	}
	if cfg.DataDir != "/srv/env" || cfg.ToolsDir != filepath.Join("/srv/env", "tools") {
		t.Errorf("dirs = %q %q, want env data dir", cfg.DataDir, cfg.ToolsDir)
	}
	if cfg.LastFMKey.Reveal() != "file key" || cfg.LogLevel != slog.LevelDebug {
		t.Errorf("file values not used: %q %v", cfg.LastFMKey.Reveal(), cfg.LogLevel)
	}
}

func TestLoadErrors(t *testing.T) {
	clearEnv(t)
	if _, err := Load(writeFile(t, `DISCORD_TOKEN="secret-token-value`)); err == nil ||
		strings.Contains(err.Error(), "secret-token-value") {
		t.Errorf("bad file: err = %v", err)
	}
	t.Setenv("ORPHEUS_LOG_LEVEL", "loud")
	if _, err := Load(writeFile(t, "")); err == nil || !strings.Contains(err.Error(), "ORPHEUS_LOG_LEVEL") {
		t.Errorf("bad level: err = %v", err)
	}
}

func TestSecretRedacted(t *testing.T) {
	cfg := Config{Token: "secret-token-value", LastFMKey: "secret-token-value"}
	var buf bytes.Buffer
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
		fmt.Fprintf(&buf, f+"\n", cfg)
		fmt.Fprintf(&buf, f+"\n", cfg.Token)
	}
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "cfg", cfg, "token", cfg.Token)
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "cfg", cfg, "token", cfg.Token)
	if strings.Contains(buf.String(), "secret-token-value") {
		t.Fatalf("token leaked:\n%s", buf.String())
	}
}
