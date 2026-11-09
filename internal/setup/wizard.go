package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/disgoorg/snowflake/v2"
)

// PortalURL is the Discord Developer Portal's application list.
const PortalURL = "https://discord.com/developers/applications"

// invitePermissions is View Channel | Send Messages | Embed Links | Connect | Speak (SPEC §7.6 step 5).
const invitePermissions = 1<<10 | 1<<11 | 1<<14 | 1<<20 | 1<<21

// InviteURL is the link that adds the bot to a server with the scopes and permissions Orpheus needs.
func InviteURL(appID snowflake.ID) string {
	return fmt.Sprintf("https://discord.com/oauth2/authorize?client_id=%s&scope=bot+applications.commands&permissions=%d", appID, invitePermissions)
}

// Wizard walks a new user from nothing to a working bot token (SPEC §7.6).
type Wizard struct {
	In         *bufio.Reader
	Out        io.Writer
	Validator  TokenValidator
	ReadSecret func() (string, error) // masked line input; nil reads a visible line from In (tests)
	OpenURL    func(url string) error // nil skips opening; the URL is always printed
	EnvPath    string                 // the settings file to append to, e.g. "orpheus.env"
}

// Run asks for the token (and optionally a Last.fm key), saves them to EnvPath, and
// returns them so startup can continue without re-reading the file.
func (w *Wizard) Run(ctx context.Context) (token, lastFMKey string, err error) {
	w.say("Welcome to Orpheus! Let's set up your bot. This takes about five minutes.\n" +
		"Orpheus needs its own Discord bot account. You'll create it on Discord's Developer Portal:\n  " + PortalURL)
	if err := w.offerOpen(PortalURL); err != nil {
		return "", "", err
	}

	steps := []string{
		"Sign in with your Discord account. Click \"New Application\" (top right), type a name such as Orpheus, tick the box to accept the terms, and click \"Create\".",
		"In the menu on the left, click \"Bot\".",
		"Click \"Reset Token\", then \"Yes, do it!\", then \"Copy\". The token is like a password for your bot: don't share it with anyone.",
		"Optional: further down the same page, \"Message Content Intent\" is only needed for typed commands like !play. Orpheus's slash commands (/play) work without it, so you can leave it off.",
	}
	for i, s := range steps {
		w.say(fmt.Sprintf("\nStep %d of %d: %s", i+1, len(steps), s))
		if i < len(steps)-1 {
			if _, err := w.ask("Press Enter when you're done."); err != nil {
				return "", "", err
			}
		}
	}

	appID, botName, token, err := w.askToken(ctx)
	if err != nil {
		return "", "", err
	}
	w.say(fmt.Sprintf("That token works: your bot is called %s.", botName))

	lastFMKey, err = w.ask("\nOptional: paste a Last.fm API key, or just press Enter to skip.\n" +
		"Last.fm tells Orpheus which songs are popular, so it finds the one you meant more often.\n" +
		"Without a key it still works. A free key takes a minute: https://www.last.fm/api/account/create")
	if err != nil {
		return "", "", err
	}

	if err := w.save(token, lastFMKey); err != nil {
		return "", "", err
	}
	w.say("\nSaved your settings to " + w.EnvPath + ". Keep this file private: it holds your bot's token.")

	invite := InviteURL(appID)
	w.say(fmt.Sprintf("\nLast step: add %s to your Discord server. Open this link, choose your server, and click \"Authorize\":\n  %s", botName, invite))
	if err := w.offerOpen(invite); err != nil {
		return "", "", err
	}
	w.say("\nAll set. Starting Orpheus...\n")
	return token, lastFMKey, nil
}

// askToken re-prompts until Discord accepts a token. Only EOF or ctx ends it early.
func (w *Wizard) askToken(ctx context.Context) (snowflake.ID, string, string, error) {
	for {
		w.say("\nPaste the token here and press Enter. It stays hidden while you type or paste.")
		token, err := w.secret()
		if err != nil {
			return 0, "", "", err
		}
		if token == "" {
			w.say("Nothing was pasted. Copy the token on the Bot page and paste it here.")
			continue
		}
		w.say("Checking the token with Discord...")
		appID, name, err := w.Validator.Validate(ctx, token)
		switch {
		case err == nil:
			return appID, name, token, nil
		case ctx.Err() != nil:
			return 0, "", "", ctx.Err()
		case errors.Is(err, ErrTokenRejected):
			w.say("Discord didn't accept that token. It may be cut off, or it was reset since you copied it. " +
				"Click \"Reset Token\" on the Bot page again, copy the new token, and paste it here.")
		default:
			w.say(fmt.Sprintf("Couldn't check the token with Discord (%v). Check your internet connection and try again.", err))
		}
	}
}

// save appends the settings to EnvPath, keeping anything already there, owner-only (SPEC §9 Secrets).
func (w *Wizard) save(token, lastFMKey string) error {
	f, err := os.OpenFile(w.EnvPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("save settings to %s: %w", w.EnvPath, err)
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil && runtime.GOOS != "windows" { // an existing file may be wider
		return fmt.Errorf("restrict %s to its owner: %w", w.EnvPath, err)
	}
	var b strings.Builder
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		b.WriteString("\n") // the file may not end with a newline
	}
	b.WriteString("DISCORD_TOKEN=" + token + "\n")
	if lastFMKey != "" {
		b.WriteString("ORPHEUS_LASTFM_KEY=" + lastFMKey + "\n")
	}
	if _, err := f.WriteString(b.String()); err != nil {
		return fmt.Errorf("save settings to %s: %w", w.EnvPath, err)
	}
	return f.Close()
}

// offerOpen asks whether to open url in the browser. Failing to open is not an error: the URL is printed.
func (w *Wizard) offerOpen(url string) error {
	if w.OpenURL == nil {
		return nil
	}
	ans, err := w.ask("Open it in your browser now? Press Enter for yes, or type n for no.")
	if err != nil {
		return err
	}
	if a := strings.ToLower(ans); a == "n" || a == "no" {
		return nil
	}
	if err := w.OpenURL(url); err != nil {
		w.say("Couldn't open the browser. Copy the link above into your browser instead.")
	}
	return nil
}

func (w *Wizard) say(s string) { fmt.Fprintln(w.Out, s) }

// ask prints prompt and reads one trimmed line. EOF means the user can't answer, so setup stops.
func (w *Wizard) ask(prompt string) (string, error) {
	w.say(prompt)
	line, err := w.In.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", fmt.Errorf("setup stopped: no more input: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func (w *Wizard) secret() (string, error) {
	if w.ReadSecret == nil {
		return w.ask("")
	}
	s, err := w.ReadSecret()
	w.say("") // masked input swallows the user's Enter
	if err != nil {
		return "", fmt.Errorf("setup stopped: read token: %w", err)
	}
	return strings.TrimSpace(s), nil
}

// OpenBrowser opens url in the default browser.
func OpenBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Run() // these launchers hand off to the browser and return quickly
}
