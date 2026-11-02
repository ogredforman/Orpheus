-- History of plays, newest = highest id. Times are unix milliseconds.
CREATE TABLE history (
    id           INTEGER PRIMARY KEY, -- only grows: trimming never deletes the newest row
    guild_id     INTEGER NOT NULL,
    title        TEXT    NOT NULL,
    artist       TEXT    NOT NULL,
    source_url   TEXT    NOT NULL,
    catalog_id   TEXT    NOT NULL,
    requested_by INTEGER NOT NULL,
    played_at    INTEGER NOT NULL
);
CREATE INDEX history_guild ON history (guild_id, id);

-- Per-guild overrides. Durations are nanoseconds; 0 means "use the default".
CREATE TABLE guild_settings (
    guild_id      INTEGER PRIMARY KEY,
    alone_timeout INTEGER NOT NULL,
    idle_timeout  INTEGER NOT NULL
);
