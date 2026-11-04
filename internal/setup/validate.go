package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// ErrTokenRejected means Discord answered but refused the token (HTTP 401).
var ErrTokenRejected = errors.New("Discord rejected the token")

// DiscordValidator is the real TokenValidator: it asks Discord's REST API which
// application the token belongs to.
type DiscordValidator struct {
	HTTP    *http.Client // default: a client with a 15 s timeout
	BaseURL string       // default: https://discord.com/api/v10
}

var _ TokenValidator = DiscordValidator{}

// Validate returns the bot's application id and username. Errors never contain the token.
func (v DiscordValidator) Validate(ctx context.Context, token string) (snowflake.ID, string, error) {
	client, base := v.HTTP, v.BaseURL
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second} // a stalled request must not hang the wizard
	}
	if base == "" {
		base = "https://discord.com/api/v10"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/applications/@me", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bot "+token)
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("could not reach Discord: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return 0, "", ErrTokenRejected
	case resp.StatusCode != http.StatusOK:
		return 0, "", fmt.Errorf("Discord answered with HTTP %d", resp.StatusCode)
	}
	var app struct {
		ID   snowflake.ID `json:"id"`
		Name string       `json:"name"`
		Bot  *struct {
			Username string `json:"username"`
		} `json:"bot"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&app); err != nil {
		return 0, "", fmt.Errorf("unexpected reply from Discord: %w", err)
	}
	name := app.Name
	if app.Bot != nil && app.Bot.Username != "" {
		name = app.Bot.Username
	}
	return app.ID, name, nil
}
