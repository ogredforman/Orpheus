package store_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/store"
)

var _ player.Store = (*store.DB)(nil)

func open(t *testing.T, path string) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func entry(guild snowflake.ID, i int) store.HistoryEntry {
	return store.HistoryEntry{
		GuildID:     guild,
		Title:       "Song " + string(rune('A'+i%26)),
		Artist:      "Artist",
		SourceURL:   "https://music.youtube.com/watch?v=x",
		RequestedBy: 42,
		PlayedAt:    time.UnixMilli(1_700_000_000_000 + int64(i)*1000),
	}
}

func TestHistoryRoundTripAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "odd #name %20", "orpheus.db") // must not be URI-parsed
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	want := store.HistoryEntry{
		GuildID: 1234567890123456789, Title: "Bohemian Rhapsody", Artist: "Queen",
		SourceURL: "https://music.youtube.com/watch?v=abc", CatalogID: "9997018",
		RequestedBy: 987654321098765432, PlayedAt: time.UnixMilli(1_700_000_000_123),
	}
	db := open(t, path)
	if err := db.AddHistory(ctx, want); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database not at %q: %v", path, err)
	}

	// Reopening must not re-run migrations (they would fail on existing tables) and keeps data.
	db = open(t, path)
	got, err := db.History(ctx, want.GuildID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].PlayedAt.Equal(want.PlayedAt) {
		t.Fatalf("History = %+v, want [%+v]", got, want)
	}
	got[0].PlayedAt = want.PlayedAt
	if got[0] != want {
		t.Errorf("History = %+v, want %+v", got[0], want)
	}
}

func TestHistoryPagingAndTrim(t *testing.T) {
	ctx := context.Background()
	db := open(t, filepath.Join(t.TempDir(), "orpheus.db"))
	const a, b snowflake.ID = 1, 2
	for i := range 503 {
		if err := db.AddHistory(ctx, entry(a, i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		if err := db.AddHistory(ctx, entry(b, i)); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name          string
		guild         snowflake.ID
		offset, limit int
		wantLen       int
		wantFirst     int // index passed to entry() for the first result
	}{
		{"first page newest first", a, 0, 10, 10, 502},
		{"second page", a, 10, 10, 10, 492},
		{"trimmed to 500", a, 0, 1000, 500, 502},
		{"last page", a, 495, 10, 5, 7},
		{"past the end", a, 500, 10, 0, 0},
		{"other guild untouched", b, 0, 10, 3, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := db.History(ctx, tt.guild, tt.offset, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.wantLen {
				t.Fatalf("len = %d, want %d", len(got), tt.wantLen)
			}
			if tt.wantLen == 0 {
				return
			}
			if want := entry(tt.guild, tt.wantFirst).PlayedAt; !got[0].PlayedAt.Equal(want) {
				t.Errorf("first PlayedAt = %v, want %v", got[0].PlayedAt, want)
			}
		})
	}
}

func TestGuildSettings(t *testing.T) {
	ctx := context.Background()
	db := open(t, filepath.Join(t.TempDir(), "orpheus.db"))

	got, err := db.GuildSettings(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got != (store.GuildSettings{GuildID: 7}) {
		t.Errorf("unset = %+v, want defaults", got)
	}

	for _, s := range []store.GuildSettings{
		{GuildID: 7, AloneTimeout: 5 * time.Minute, IdleTimeout: 0},
		{GuildID: 7, AloneTimeout: 0, IdleTimeout: 90 * time.Second},
	} {
		if err := db.SetGuildSettings(ctx, s); err != nil {
			t.Fatal(err)
		}
		got, err := db.GuildSettings(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		if got != s {
			t.Errorf("GuildSettings = %+v, want %+v", got, s)
		}
	}
	if other, _ := db.GuildSettings(ctx, 8); other != (store.GuildSettings{GuildID: 8}) {
		t.Errorf("other guild = %+v, want defaults", other)
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orpheus.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if s, err := store.Open(context.Background(), path); err == nil {
		s.Close()
		t.Fatal("Open succeeded on a database from a newer version")
	}
}

func TestRules(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orpheus.db")
	db := open(t, path)
	const g, other = snowflake.ID(1), snowflake.ID(2)
	add := []store.PermissionRule{
		{GuildID: g, Command: "skip", Kind: store.DenyUser, TargetID: 30},
		{GuildID: g, Command: "controls", Kind: store.AllowRole, TargetID: 10},
		{GuildID: g, Command: "skip", Kind: store.DenyRole, TargetID: 20},
		{GuildID: g, Command: "skip", Kind: store.DenyRole, TargetID: 20}, // duplicate: ignored
		{GuildID: other, Command: "all", Kind: store.DenyRole, TargetID: 40},
	}
	for _, r := range add {
		if err := db.AddRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.Rules(ctx, g)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.PermissionRule{add[1], add[2], add[0]}
	if !slices.Equal(got, want) {
		t.Fatalf("Rules = %v, want %v", got, want)
	}

	if n, err := db.RemoveRules(ctx, g, "skip", 30); err != nil || n != 1 {
		t.Fatalf("RemoveRules(one) = %d, %v; want 1", n, err)
	}
	if n, err := db.RemoveRules(ctx, g, "controls", 0); err != nil || n != 1 {
		t.Fatalf("RemoveRules(all) = %d, %v; want 1", n, err)
	}
	db.Close()
	db = open(t, path) // rules survive a reopen
	if got, _ := db.Rules(ctx, g); !slices.Equal(got, []store.PermissionRule{add[2]}) {
		t.Fatalf("after removing: %v", got)
	}
	if got, _ := db.Rules(ctx, other); len(got) != 1 {
		t.Fatalf("other guild's rules = %v, want untouched", got)
	}
}
