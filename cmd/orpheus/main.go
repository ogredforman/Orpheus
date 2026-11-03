package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/bot"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/config"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
	"github.com/ogredforman/Orpheus/internal/setup"
	"github.com/ogredforman/Orpheus/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) > 1 && os.Args[1] == "search" {
		if err := runSearch(ctx, os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			stop()
			os.Exit(1)
		}
		return
	}

	cfg, err := config.Load("orpheus.env")
	if err != nil {
		slog.Error("Could not load settings.", "error", err)
		stop()
		os.Exit(1)
	}
	if cfg.Token == "" {
		fmt.Fprintln(os.Stderr, noTokenMessage)
		stop()
		os.Exit(1)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	// A signal during startup cancels ctx mid-step; that's a normal exit, not a failure.
	if err := run(ctx, cfg, logger); err != nil && ctx.Err() == nil {
		logger.Error("Orpheus stopped because of an error.", "error", err)
		stop()
		os.Exit(1)
	}
}

// run prepares the tools and the database, then serves Discord until ctx is cancelled (SPEC §7.5).
func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	logger.Info("Starting Orpheus.")
	inst := &setup.Installer{Dir: cfg.ToolsDir, Log: logger}
	tools, err := inst.Ensure(ctx)
	if err != nil {
		return fmt.Errorf("tools: %w", err)
	}
	go inst.UpdateLoop(ctx)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	db, err := store.Open(ctx, filepath.Join(cfg.DataDir, "orpheus.db"))
	if err != nil {
		return err
	}
	defer db.Close() // after Run: workers have stopped (or the 10 s deadline passed and Store calls just fail)

	clk := clock.Real()
	return bot.Run(ctx, cfg.Token.Reveal(), bot.Deps{
		Streamer: &audio.Streamer{YtDlp: tools.YtDlp, Deno: tools.Deno, FFmpeg: tools.FFmpeg},
		Store:    db,
		Searcher: &search.Searcher{
			Catalog:    &search.CachedCatalog{Catalog: &deezer.Client{}, Clock: clk},
			Popularity: &search.CachedPopularity{Popularity: &lastfm.Client{Key: cfg.LastFMKey.Reveal()}, Clock: clk},
			Audio:      &audio.YtDlp{Path: tools.YtDlp, Deno: tools.Deno},
			Clock:      clk,
		},
		Clock: clk,
		Log:   logger,
	})
}

// noTokenMessage explains what to do when no bot token is configured (SPEC §7.5 step 2).
// shortcut: same message with or without a terminal because there's no setup wizard yet; PLAN 2.19 adds the wizard and its terminal check.
const noTokenMessage = "Orpheus needs a Discord bot token. Put DISCORD_TOKEN=<your token> in orpheus.env next to the program, or with Docker pass -e DISCORD_TOKEN=<your token>. The README's setup section shows how to get a token."
