// Package config loads process-wide settings from environment variables and
// an optional orpheus.env file (KEY=value). Environment variables win.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Secret is a string that never prints its value through fmt or slog.
type Secret string

const redacted = "[redacted]"

// Format covers every fmt verb, including ones that would bypass String.
func (Secret) Format(f fmt.State, _ rune)   { io.WriteString(f, redacted) }
func (Secret) LogValue() slog.Value         { return slog.StringValue(redacted) }
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Reveal returns the real value. Call it only where the secret is used.
func (s Secret) Reveal() string { return string(s) }

// Config holds process-wide settings (SPEC §6.1).
type Config struct {
	Token     Secret // DISCORD_TOKEN; the only required setting
	LastFMKey Secret // ORPHEUS_LASTFM_KEY; empty means no Last.fm (search ranks on Deezer alone)
	DataDir   string // ORPHEUS_DATA_DIR, default "data"
	ToolsDir  string // ORPHEUS_TOOLS_DIR, default "<DataDir>/tools"
	LogLevel  slog.Level
}

// Load reads the file at path (a missing file is fine), then overlays
// environment variables, then applies defaults.
func Load(path string) (Config, error) {
	vals := map[string]string{}
	f, err := os.Open(path)
	switch {
	case err == nil:
		vals, err = parse(f)
		f.Close()
		if err != nil {
			return Config{}, fmt.Errorf("read %s: %w", path, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return Config{}, fmt.Errorf("open %s: %w", path, err)
	}

	get := func(key, def string) string {
		if v, ok := os.LookupEnv(key); ok && v != "" {
			return v
		}
		if v := vals[key]; v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		Token:     Secret(get("DISCORD_TOKEN", "")),
		LastFMKey: Secret(get("ORPHEUS_LASTFM_KEY", "")),
		DataDir:   get("ORPHEUS_DATA_DIR", "data"),
	}
	cfg.ToolsDir = get("ORPHEUS_TOOLS_DIR", filepath.Join(cfg.DataDir, "tools"))
	level := get("ORPHEUS_LOG_LEVEL", "info")
	if err := cfg.LogLevel.UnmarshalText([]byte(level)); err != nil {
		return Config{}, fmt.Errorf("ORPHEUS_LOG_LEVEL %q: want debug, info, warn, or error", level)
	}
	return cfg, nil
}

// parse reads KEY=value lines. Blank lines and lines starting with # are
// skipped; values may be wrapped in matching single or double quotes.
// A # after a value is part of the value. Errors name the line number only,
// never its content, since a line may hold the token.
func parse(r io.Reader) (map[string]string, error) {
	vals := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff")) // Notepad's UTF-8 BOM
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("line %d: want KEY=value", n)
		}
		val = strings.TrimSpace(val)
		if len(val) > 0 && (val[0] == '"' || val[0] == '\'') {
			if len(val) < 2 || val[len(val)-1] != val[0] {
				return nil, fmt.Errorf("line %d: a quoted value must end with its closing quote", n)
			}
			val = val[1 : len(val)-1]
		}
		vals[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return vals, nil
}
