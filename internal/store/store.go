package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/snowflake/v2"
	_ "modernc.org/sqlite" // pure-Go SQLite driver, registers "sqlite"
)

// historyMax is how many plays each guild keeps (SPEC §8 Persistence).
const historyMax = 500

//go:embed migrations/*.sql
var migrations embed.FS

// DB is the SQLite-backed store. It implements player.Store and is safe for
// concurrent use by every guild worker.
type DB struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path and applies pending migrations.
func Open(ctx context.Context, path string) (*DB, error) {
	// A plain name, not a "file:" URI, so '%', '#' and Windows drive paths are taken literally.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	// One connection serializes writes from all guild workers, so SQLite never reports "busy".
	db.SetMaxOpenConns(1)
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{db: db}, nil
}

// Close closes the database.
func (s *DB) Close() error { return s.db.Close() }

// migrate applies each migrations/NNNN_*.sql above the database's user_version,
// one transaction per file.
func migrate(ctx context.Context, db *sql.DB) error {
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	files, err := fs.ReadDir(migrations, "migrations") // sorted by name
	if err != nil {
		return err
	}
	latest := 0
	for _, f := range files {
		num, _, _ := strings.Cut(f.Name(), "_")
		version, err := strconv.Atoi(num)
		if err != nil {
			return fmt.Errorf("migration %s: bad name", f.Name())
		}
		latest = version
		if version <= current {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + f.Name())
		if err != nil {
			return err
		}
		if err := inTx(ctx, db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(body)); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version))
			return err
		}); err != nil {
			return fmt.Errorf("migration %s: %w", f.Name(), err)
		}
	}
	if current > latest {
		return fmt.Errorf("database schema version %d is newer than this Orpheus (%d); update Orpheus", current, latest)
	}
	return nil
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// AddHistory records a play and trims the guild's history to the newest historyMax entries.
func (s *DB) AddHistory(ctx context.Context, e HistoryEntry) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO history (guild_id, title, artist, source_url, catalog_id, requested_by, played_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			int64(e.GuildID), e.Title, e.Artist, e.SourceURL, e.CatalogID, int64(e.RequestedBy), e.PlayedAt.UnixMilli()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`DELETE FROM history WHERE guild_id = ? AND id NOT IN
			 (SELECT id FROM history WHERE guild_id = ? ORDER BY id DESC LIMIT ?)`,
			int64(e.GuildID), int64(e.GuildID), historyMax)
		return err
	})
	if err != nil {
		return fmt.Errorf("add history: %w", err)
	}
	return nil
}

// History returns up to limit of the guild's plays, newest first, skipping offset.
func (s *DB) History(ctx context.Context, guildID snowflake.ID, offset, limit int) ([]HistoryEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT title, artist, source_url, catalog_id, requested_by, played_at
		 FROM history WHERE guild_id = ? ORDER BY id DESC LIMIT ? OFFSET ?`,
		int64(guildID), limit, offset)
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		e := HistoryEntry{GuildID: guildID}
		var by, at int64
		if err := rows.Scan(&e.Title, &e.Artist, &e.SourceURL, &e.CatalogID, &by, &at); err != nil {
			return nil, fmt.Errorf("history: %w", err)
		}
		e.RequestedBy = snowflake.ID(by)
		e.PlayedAt = time.UnixMilli(at)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	return out, nil
}

// GuildSettings returns the guild's overrides; a guild with none gets zero durations (defaults).
func (s *DB) GuildSettings(ctx context.Context, guildID snowflake.ID) (GuildSettings, error) {
	g := GuildSettings{GuildID: guildID}
	var alone, idle int64
	err := s.db.QueryRowContext(ctx,
		`SELECT alone_timeout, idle_timeout FROM guild_settings WHERE guild_id = ?`,
		int64(guildID)).Scan(&alone, &idle)
	switch {
	case err == sql.ErrNoRows:
		return g, nil
	case err != nil:
		return g, fmt.Errorf("guild settings: %w", err)
	}
	g.AloneTimeout, g.IdleTimeout = time.Duration(alone), time.Duration(idle)
	return g, nil
}

// SetGuildSettings stores the guild's overrides, replacing any previous ones.
func (s *DB) SetGuildSettings(ctx context.Context, g GuildSettings) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO guild_settings (guild_id, alone_timeout, idle_timeout) VALUES (?, ?, ?)
		 ON CONFLICT (guild_id) DO UPDATE SET alone_timeout = excluded.alone_timeout, idle_timeout = excluded.idle_timeout`,
		int64(g.GuildID), int64(g.AloneTimeout), int64(g.IdleTimeout))
	if err != nil {
		return fmt.Errorf("set guild settings: %w", err)
	}
	return nil
}
