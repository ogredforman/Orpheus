// Package setup runs the first-run wizard and installs the external tools.
package setup

import (
	"context"

	"github.com/disgoorg/snowflake/v2"
)

// TokenValidator checks a bot token against Discord.
type TokenValidator interface {
	Validate(ctx context.Context, token string) (appID snowflake.ID, botName string, err error)
}

// ToolInstaller downloads, verifies, and locates the external tools.
type ToolInstaller interface {
	Ensure(ctx context.Context) (Tools, error)
}

// Tools holds absolute paths to the external binaries.
type Tools struct {
	YtDlp  string
	FFmpeg string
	Deno   string
}
