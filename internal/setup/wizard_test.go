package setup

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInviteURL(t *testing.T) {
	want := "https://discord.com/oauth2/authorize?client_id=42&scope=bot+applications.commands&permissions=3165184"
	if got := InviteURL(42); got != want {
		t.Errorf("InviteURL = %q, want %q", got, want)
	}
}

func TestWizard(t *testing.T) {
	tests := []struct {
		name     string
		input    string // portal y/n, 3 Enters, tokens..., last.fm, invite y/n
		existing string // prior orpheus.env content
		wantKey  string
		wantFile string
		wantOpen []string
		wantOut  []string
	}{
		{
			name:     "bad token then good, skip last.fm",
			input:    "\n\n\n\nwrong\n\ntok-XYZ\n\n\n",
			wantFile: "DISCORD_TOKEN=tok-XYZ\n",
			wantOpen: []string{PortalURL, InviteURL(7)},
			wantOut:  []string{"Step 1 of 4", "Step 4 of 4", "didn't accept", "Nothing was pasted", "called Orpheus", InviteURL(7)},
		},
		{
			name:     "decline browser, own last.fm key, keeps existing settings",
			input:    "n\n\n\n\ntok-XYZ\nabc123\nno\n",
			existing: "ORPHEUS_LOG_LEVEL=debug",
			wantKey:  "abc123",
			wantFile: "ORPHEUS_LOG_LEVEL=debug\nDISCORD_TOKEN=tok-XYZ\nORPHEUS_LASTFM_KEY=abc123\n",
			wantOut:  []string{InviteURL(7)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := filepath.Join(t.TempDir(), "orpheus.env")
			if tt.existing != "" {
				if err := os.WriteFile(env, []byte(tt.existing), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var out strings.Builder
			var opened []string
			w := &Wizard{
				In:        bufio.NewReader(strings.NewReader(tt.input)),
				Out:       &out,
				Validator: fakeValidator{token: "tok-XYZ", appID: 7, botName: "Orpheus"},
				OpenURL:   func(u string) error { opened = append(opened, u); return nil },
				EnvPath:   env,
			}
			token, key, err := w.Run(context.Background())
			if err != nil || token != "tok-XYZ" || key != tt.wantKey {
				t.Fatalf("Run = %q, %q, %v; want tok-XYZ, %q", token, key, err, tt.wantKey)
			}
			got, _ := os.ReadFile(env)
			if string(got) != tt.wantFile {
				t.Errorf("orpheus.env = %q, want %q", got, tt.wantFile)
			}
			if st, _ := os.Stat(env); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
				t.Errorf("orpheus.env mode = %v, want 0600", st.Mode().Perm())
			}
			if strings.Join(opened, " ") != strings.Join(tt.wantOpen, " ") {
				t.Errorf("opened %v, want %v", opened, tt.wantOpen)
			}
			for _, s := range tt.wantOut {
				if !strings.Contains(out.String(), s) {
					t.Errorf("output lacks %q", s)
				}
			}
			if strings.Contains(out.String(), "tok-XYZ") {
				t.Error("output echoes the token")
			}
		})
	}
}

func TestWizardStopsAtEOF(t *testing.T) {
	env := filepath.Join(t.TempDir(), "orpheus.env")
	w := &Wizard{
		In:        bufio.NewReader(strings.NewReader("\n\n\n\nwrong\n")),
		Out:       &strings.Builder{},
		Validator: fakeValidator{token: "tok-XYZ"},
		EnvPath:   env,
	}
	if _, _, err := w.Run(context.Background()); err == nil {
		t.Fatal("Run succeeded on exhausted input")
	}
	if _, err := os.Stat(env); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orpheus.env written without a valid token: %v", err)
	}
}

func TestWizardUsesMaskedReader(t *testing.T) {
	calls := 0
	w := &Wizard{
		In:         bufio.NewReader(strings.NewReader("\n\n\n\n")), // 3 Enters + skip last.fm; no portal prompt (OpenURL nil)
		Out:        &strings.Builder{},
		Validator:  fakeValidator{token: "tok-XYZ", appID: 1, botName: "B"},
		ReadSecret: func() (string, error) { calls++; return " tok-XYZ ", nil },
		EnvPath:    filepath.Join(t.TempDir(), "orpheus.env"),
	}
	if token, _, err := w.Run(context.Background()); err != nil || token != "tok-XYZ" || calls != 1 {
		t.Errorf("Run = %q, %v after %d secret reads", token, err, calls)
	}
}
