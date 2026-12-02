# Orpheus — System Specification

> **Audience:** the project owner and AI coding agents. Source of truth for *what* the system is
> and *why*. For *how and in what order* to build it, see [`PLAN.md`](./PLAN.md).
>
> **Status:** Pre-prototype

## 1. Summary

Orpheus is an open-source (AGPL-3.0) Discord music bot built to be self-hosted by anyone: a Windows exe, a Linux/macOS binary, or a Docker image, configured with nothing but a bot token. A first-run wizard walks the user through creating the Discord app.

Its core idea is search that finds the song you meant. Most bots send the query straight to YouTube, which ranks videos, not songs. Orpheus first identifies the canonical recording from a music catalog (Deezer, with Last.fm listener counts as a second popularity signal), penalizes live/remix/cover variants the query didn't ask for, then finds that exact recording's audio on YouTube Music. Users can correct a wrong pick in one click.

## 2. Problem statement

- Existing bots play "Live" versions and unrelated songs because they trust YouTube's video ranking. They often miss very popular songs even when the title and artist are typed exactly.
- Self-hosting existing bots means running several services (Lavalink + JVM, Python environments) and following guides that assume Discord Developer Portal knowledge.
- Target users are self-hosters running one bot for one to a handful of servers, on anything from a Windows PC to a headless Linux box. Server members type song names casually and from memory.

## 3. Goals

1. `/play` picks the intended studio recording for ≥90% of the search golden set (about 50 queries), on the first pick.
2. Self-hosting needs only a bot token. The bot ships as one binary per platform plus a Docker image, and downloads its own helper tools.
3. The first-run wizard takes a new user from no Discord app to the bot in their server.
4. All playback and queue control happens through slash commands and Discord components.
5. No single track, source, or server failure crashes the process or interrupts another server's playback.
6. Every platform's release binary builds locally with `CGO_ENABLED=0` in seconds.

## 4. Non-goals (for now)

- `/volume` (Discord's per-user volume covers it; loudness normalization replaces it).
- A web UI.
- Restoring the queue after a restart.
- Public-scale hosting: sharding, multi-process, thousands of servers.

The design must not preclude:
- **Sharding later.** Per-guild state lives only in that guild's worker; nothing global and mutable outside the bot adapter.
- **Prefix commands later.** Command logic is independent of how a command arrived (slash or text).
- **More catalogs or sources later.** Catalogs and audio sources sit behind interfaces.

## 5. Product principles

- **Studio recording by default.** Search returns the original studio recording unless the query contains a variant word (live, remix, cover, acoustic, karaoke, sped up, slowed, nightcore, instrumental, demo, unplugged, mix, etc.). A variant the query didn't ask for is a search bug.
- **Wrong picks are one click from fixed.** Every auto-picked track offers a "Not this one?" control listing the next candidates. Low-confidence searches show choices instead of guessing.
- **Token is the only required setting.** Every other setting has a working default. Missing helper tools are downloaded automatically, and missing optional keys degrade gracefully.
- **Failures stay contained.** A failing track is skipped with a message. A failing guild worker is restarted without affecting other guilds. Nothing a user can type crashes the process.
- **Discord-native interaction.** Everything is controlled through slash commands, autocomplete, buttons, and select menus. No web UI.
- **Optional services stay optional.** Last.fm improves ranking but is never required. If it fails, search continues on Deezer data alone.
- **Local builds, no cgo.** Every dependency must be pure Go so all platforms cross-compile from the developer's machine. Adding a cgo dependency needs an explicit SPEC change.
- **Streams, not files.** Audio streams through yt-dlp → ffmpeg → Discord and is never stored on disk.

## 6. Domain model

### 6.1 Entities

| Entity | Purpose | Key fields |
|---|---|---|
| CatalogTrack | A recording as known by a music catalog | catalog id, title, artist, album, album cover URL, duration, ISRC, catalog rank |
| Candidate | A CatalogTrack scored against a query | track, text score, popularity score, listeners, variant penalty, total score, AudioRef (only for catalog-miss choices, which are YouTube videos) |
| SearchResult | Outcome of resolving a query | ranked candidates, chosen candidate (or none if low confidence), confident flag |
| AudioRef | A playable source for a track | source URL (YouTube/YouTube Music/other), title, uploader, duration, direct stream URL (optional; expires after hours, never logged) |
| Track | What gets queued and played | display title, artist, duration, AudioRef, CatalogTrack (optional; absent for direct URLs), alternatives (remaining candidates) |
| QueueEntry | A track in a guild's queue | id (stable while queued), Track, requested by (user id), added at |
| GuildPlayer | Per-guild playback state, owned by one worker | guild id, voice channel id, now playing, queue, paused, loop mode (off, track, queue; reset on leave), idle timers |
| HistoryEntry | A completed or skipped play | guild id, title, artist, source URL, catalog id, requested by, played at |
| GuildSettings | Per-guild overrides | guild id, alone-timeout, idle-timeout |
| PermissionRule | Who may use a command in a guild (ADR 0002) | guild id, command or group (`controls`, `queue`, `all`), kind (allow role, deny role, deny user), role or user id |
| Config | Process-wide settings | bot token, Last.fm key, data dir, tools dir, log level |

### 6.2 Relationships

```
Guild 1─1 GuildPlayer 1─* QueueEntry *─1 Track 1─1 AudioRef
Track *─0..1 CatalogTrack
SearchResult 1─* Candidate 1─1 CatalogTrack
Guild 1─* HistoryEntry
Guild 1─0..1 GuildSettings
Guild 1─* PermissionRule
```

## 7. Core flows

### 7.1 Search (query → Track)

1. If the input is a URL, skip to step 9 with that URL.
2. Normalize the query: lowercase, Unicode fold, strip punctuation and apostrophes ("don't" = "dont", "believin'" ≈ "believing"), then tokenize. Detect variant words.
3. Search Deezer with the raw query (top 25). If Deezer fails or returns nothing, go to step 10. Deezer's search leaves out some originals of major hits (The Killers' studio "Mr. Brightside", Adele's "Rolling in the Deep") that its artist top tracks have, so also fetch the top 50 tracks of up to 3 likely artists and add those whose song name is in the query. Likely artists, in order: the query words left over after the song name ("rolling in the deep adele" → Adele), the artists of Last.fm's 3 best `track.search` matches (the best can be a featured credit: "Apologize" is Timbaland's first, OneRepublic's second), and artists with several versions of the song in the results (the first 3 found are used, so Last.fm's matches can leave no room for these). Artist names match ignoring case, accents, and a leading "the"; among same-named Deezer artists the one with the most fans wins. These lookups share a short timeout and are skipped on error. Tracks of the song by a likely artist are "likely tracks".
4. Compute a text score per candidate: fuzzy token overlap between the query and title + artist, and between the candidate's song name (title without its qualifier, e.g. "(2013 Remaster)"; a " / " pairing like "A / B" reads as song "A") and the query, so leaving out the artist or a qualifier costs nothing. Tolerate small typos and trailing-letter differences.
5. Fetch Last.fm listener counts for every likely track plus the top 10 other candidates by text score, concurrently, with a short timeout and a cache. Look up the song name, not the full title. Look up the exact artist name first, and use Last.fm autocorrect only if that finds nothing. An artist name with accents is also looked up without them, and the higher count wins (Deezer's "Jason Derülo" is a near-empty Last.fm page next to "Jason Derulo"). Skip on error, and count an answer for a different artist (Last.fm autocorrect) as 0.
6. Compute the total score: weighted text score + linear Deezer rank + Last.fm listeners relative to this search's most-listened candidate − variant penalty (variant in candidate but not in query, or asked for in the query but missing from the candidate). An original has 10–100× a cover's listeners, which a fixed log scale flattened. Weights live in one place and are tuned against the golden set.
7. If the best total is below the confidence threshold, or within a small margin of the runner-up with a different song, return a non-confident SearchResult (the caller shows choices).
8. Find audio for the chosen CatalogTrack:
   1. Search YouTube Music "Songs" for "artist title". The top 5 results are checked (the right song can sit below a "feat." version): InnerTube returns them in one request, and only the yt-dlp fallback pays about 2 s of extraction per result (§9 Latency). The duration tolerance stays 3 s, or 5 s when the result's title and artist match the catalog track exactly (Deezer and YouTube Music can disagree by a few seconds on the same release).
   2. Pick the first result with duration within ±3 s (±5 s for an exact title and artist match) and a title/artist match.
   3. If none matches, search regular YouTube with the same query, apply the same duration and match checks, and apply the variant penalty to video titles.
   4. If still none, try the next candidate (up to 3), but only another version of the same song by the same artist, and only if its qualifier is plainly studio, e.g. a remaster or feat., never an unnamed one like "(from One Night In Malibu)" and never another artist's song of the same name. If none has audio, show the remaining candidates (minus those known to have no audio) as choices; fail with "couldn't find audio" only when none remain.
9. URL path: resolve metadata through yt-dlp into an AudioRef. Unsupported or failing URLs return a user-facing error.
10. Catalog-miss fallback: search YouTube directly, rank by text score with the variant penalty on titles, and always return non-confident (show choices).

### 7.2 /play

1. The user must be in a voice channel. If the bot is already playing in a different channel of that guild, reply with an ephemeral error.
2. Defer the interaction (Discord requires a reply within 3 s).
3. If the value came from autocomplete (`dz:<id>`), resolve that exact catalog track and go to step 8 of 7.1. Otherwise run search.
4. Confident: enqueue, then reply with an embed (title, artist, duration, queue position) and a "Not this one?" button.
5. Non-confident: reply with a select menu of the top 5. Selecting one enqueues it; the menu expires after 60 s.
6. If nothing is playing, the worker joins voice and starts playback.

### 7.3 "Not this one?"

1. Clicking opens a select menu with the next 4 candidates from Track.alternatives (fetched lazily if needed). Anyone in the bot's voice channel can use it, not only the requester; the menu is ephemeral and tied to the queue entry, so it never expires (a late pick gets the step 3 message).
2. Choosing one replaces that QueueEntry in place. If it's the current track, playback restarts with the replacement.
3. If the entry was already played or removed, reply ephemerally that it can no longer be changed.

### 7.4 Playback (guild worker)

1. One goroutine per active guild owns the GuildPlayer and processes commands from a channel. No other code mutates its state.
2. For each track: ffmpeg reads from a pipe: the AudioRef's direct stream URL when it has one (found by the native client during search, ADR 0001), fetched by Orpheus with HTTP `Range` requests (a plain GET is throttled to about real time) and resumed at the byte offset reached when a connection drops or stalls, else yt-dlp's download of the source URL; a direct URL that fails before the first audio falls back to yt-dlp. ffmpeg outputs Opus in Ogg with EBU R128 loudness normalization to -16 LUFS. Read Opus packets from the Ogg stream and send them to the voice connection at 20 ms per frame.
3. On track end: write a HistoryEntry, put the entry back as the loop mode says (front for track loop, back for queue loop; a skipped-after-error entry never loops), start the next entry, update the now-playing message. The upcoming entry's stream (the playing one again under track loop) is opened while the previous one plays, so a skip or a track end switches without a gap; it is closed and reopened if the upcoming entry changes. The prepared stream idles until the switch; the fetcher's Range resume and yt-dlp's retries cover a connection YouTube dropped meanwhile, and direct URLs stay valid far longer than a track. If that still fails, step 4's retry runs and the gap comes back.
4. On stream error, including expired source URLs: retry once with a freshly resolved URL (through yt-dlp). If that fails, post "Skipped <title>: <reason>" and continue.
5. On voice disconnect: reconnect with backoff up to 3 times, then stop and clear the queue with a message.
6. A panic inside a worker is recovered and logged. The worker leaves voice, posts an error in the last-used channel, and is recreated on the next command.
7. Idle rules: leave after the configured alone-timeout (default 2 min) with no non-bot users, or after the idle-timeout (default 5 min) with an empty queue.

### 7.5 First run and startup

1. Load config from environment variables, then `orpheus.env` in the working directory. Environment variables win.
2. If no token is set and stdin is a terminal, run the setup wizard (7.6). If no token is set and stdin is not a terminal (Docker), exit with a message pointing to the setup section of the self-hosting guide (`docs/SELF-HOSTING.md`).
3. Ensure the helper tools: use ffmpeg and Deno from PATH if present. Otherwise download them into the tools dir, verify checksums, and mark them executable. yt-dlp is always the verified copy in the tools dir, even when PATH has one, because YouTube breaks old yt-dlp often and only that copy is updated (step 4); a PATH yt-dlp is used, with a warning, only when that download fails.
4. Check for yt-dlp updates at startup and every 24 h, applying them without restarting the process.
5. Open SQLite and run migrations, connect to the gateway, and register slash commands globally.
6. On SIGINT/SIGTERM: stop workers, leave voice, close the DB, exit within 10 s.

### 7.6 Setup wizard

1. Explain what the wizard does. Offer to open the Discord Developer Portal in the browser, and print the URL either way.
2. Walk through the steps one at a time, waiting for Enter between them: create the application, open Bot, reset/copy the token, and enable the Message Content intent (explained as optional, needed only for prefix commands).
3. Prompt for the token with masked input, then validate it against the Discord API. On failure, explain the likely cause and re-prompt.
4. Optionally prompt for a Last.fm key, explaining that search ranks on Deezer alone without one (Enter skips).
5. Write `orpheus.env` with restrictive permissions. Print and offer to open the invite URL, pre-built with the bot's application id, the `bot` and `applications.commands` scopes, and the required permissions (View Channel, Send Messages, Embed Links, Connect, Speak).
6. Continue into normal startup.

## 8. Functional requirements

**Search**
- [P] Query normalization, variant detection, text scoring, and weighted total scoring as in 7.1.
- [P] Deezer catalog client, Last.fm listener client, and YouTube/YouTube Music search via yt-dlp, each behind an interface (10.3).
- [P] `orpheus search "<query>"` CLI subcommand prints ranked candidates with score breakdowns and the chosen AudioRef.
- [P] Golden set: about 50 queries with expected artist + title, run as a test against recorded fixtures, reporting the first-pick accuracy.
- [M] Golden set passes at ≥90% first-pick accuracy.
- [M] Confidence threshold and catalog-miss fallback as in 7.1 steps 7 and 10.
- [M] In-memory TTL cache for Deezer searches and Last.fm listener counts.
- [M] Direct URLs for any yt-dlp-supported site skip search.
- [L] Spotify track links resolved through their title and artist into the search pipeline.
- [L] YouTube/SoundCloud playlist URLs.

**Audio and voice**
- [P] Spike: join a voice channel through disgo with dave-go DAVE and play one track through yt-dlp → ffmpeg → Ogg demux. Done when audio is heard in a real channel.
- [M] Per-guild worker owning playback as in 7.4, including retry, skip-on-failure, reconnect, and panic recovery.
- [M] EBU R128 loudness normalization in ffmpeg.
- [M] Idle and alone timeouts with defaults of 5 min and 2 min, overridable per guild.

**Commands and interactions**
- [M] `/play <query>` with autocomplete from Deezer, ranked like search (§7.1 steps 3–7; without Last.fm if it is too slow) so the top entry is what the typed query plays (up to 25 entries, "Title — Artist (m:ss)", value `dz:<id>`), responding within Discord's 3 s autocomplete limit and returning nothing rather than erroring on timeout.
- [M] "Not this one?" button and the low-confidence choice menu (7.2, 7.3).
- [M] `/pause`, `/resume`, `/skip`, `/stop` (stops playback, clears the queue, leaves voice).
- [M] `/queue show` shows now playing plus the queue (Discord allows no bare `/queue` next to subcommands), 10 per page, with previous/next buttons.
- [M] `/queue move <from> <to>`, `/queue swap <a> <b>`, and `/queue remove <position>`, 1-based positions, validated with clear errors. The playing track isn't in the queue (use `/skip`).
- [M] `/queue clear` empties the queue (the playing track keeps playing) and says how many songs it removed.
- [M] `/shuffle` shuffles the queue once (the playing track keeps playing; it isn't a mode).
- [M] `/history` shows the last 500 plays per guild, 10 per page, with a select menu to re-queue an entry.
- [M] A now-playing message with Pause/Resume, Skip, and Stop buttons, updated on track change and kept at the bottom of its channel.
- [M] Users not in the bot's voice channel get an ephemeral error for playback-changing commands.
- [M] Command permissions (ADR 0002): `/settings` only for Administrator or Manage Server; admins can limit a command or group to chosen roles, or take it from chosen roles or users, with `/settings permissions`. Viewing the queue and changing it are separate targets. Buttons and menus follow the command they act as.
- [L] Optional prefix commands (default off, configurable prefix) mapping to the same command logic.
- [M] `/loop <off|track|queue>` until the bot leaves voice: track repeats the playing song (`/skip` moves on and repeats the next one), queue puts each song at the back when it ends or is skipped. Each repeat is a history entry, and the now-playing message shows the mode.

**Setup and distribution**
- [M] Config from env vars and `orpheus.env` (7.5 step 1).
- [M] Setup wizard (7.6).
- [M] Automatic download and checksum verification of yt-dlp, ffmpeg, and Deno, preferring PATH for ffmpeg and Deno (yt-dlp is always the managed copy); yt-dlp auto-update.
- [M] Last.fm key supplied by the user via `ORPHEUS_LASTFM_KEY` (no built-in key ships); without one, search ranks on Deezer alone.
- [M] Dockerfile and docker-compose example with ffmpeg, yt-dlp, and Deno bundled, and a `/data` volume.
- [M] Build script producing Windows, Linux, and macOS binaries for amd64 and arm64 locally.
- [M] README: what Orpheus is, quick start (exe and Docker), how to use it, and links to the self-hosting guide.
- [M] Self-hosting guide (`docs/SELF-HOSTING.md`): Developer Portal walkthrough with screenshots for Docker users, troubleshooting, configuration, getting your own Last.fm key, and building from source.
- [M] Optional CI that runs gofmt, vet, and tests on PRs and pushes to main (never required to release).

**Persistence**
- [M] SQLite store for history and guild settings, with migrations applied at startup.
- [M] History trimmed to the latest 500 entries per guild.

## 9. Non-functional requirements

- **Portability:** `CGO_ENABLED=0 go build` succeeds for windows/linux/darwin × amd64/arm64. CI must never be required for a release.
- **Build time:** a full cross-platform build on the developer's machine finishes in under 2 minutes.
- **Latency:** `/play` to first audio in under 1 s for a confident search on a typical home connection (ADR 0001). Autocomplete responds within 2.5 s or returns empty.
- **Footprint:** the bot process (excluding ffmpeg/yt-dlp child processes) stays under 100 MB RSS while playing in one guild.
- **Resilience:** an injected failure in one guild (stream error, panic) leaves another guild's playback uninterrupted (covered by a test). The process never exits on user input. A broken IPv6 route to YouTube never slows yt-dlp: Orpheus dials YouTube over IPv6 and IPv4 at startup and every 10 min, and adds `--force-ipv4` only while IPv6 fails and IPv4 works, so IPv6-only hosts are unaffected. A gateway reconnect storm can't burn the token: past 5 identifies in 10 min, each further identify waits 1, 5, 15, then 60 min (reset once a session stays up 10 min), with one Error line per wait; the process keeps running. No single logged value exceeds 2 KB.
- **Shutdown:** SIGINT/SIGTERM exits cleanly within 10 s.
- **Secrets:** the token is never logged, at any log level, and neither are the voice gateway's session token and encryption key (disgo's Debug payload dumps pass `config.Redact`). `orpheus.env` is written with owner-only permissions where the OS supports it.
- **Logs:** stdout and `<data dir>/orpheus.log` (owner-only, moved to `orpheus.log.1` at 5 MB, one old file kept; ADR 0003). A voice drop or reconnect logs one Warn line with guild, channel, the error (with the gateway close code), track, position, and time since joining and since the last packet.
- **Supply chain:** downloaded tool binaries are checksum-verified before use. yt-dlp is always such a download (7.5 step 3), so updates to it are verified too.
- **Data portability:** all state is in one SQLite file in the data dir.

## 10. Architecture

```
Discord gateway/voice ──> internal/bot (disgo adapter: commands, components, autocomplete)
                              │                 │
                              ▼                 ▼
                     internal/search      internal/player (guild workers, queue)
                     │     │      │             │            │
                 Catalog Popularity AudioSearch  Voice     Streamer (yt-dlp → ffmpeg → Ogg/Opus)
                 (Deezer) (Last.fm) (yt-dlp)    (disgo+dave-go)
                                                │
                                          internal/store (SQLite)
```

### 10.1 Technology choices

| Concern | Choice | Notes |
|---|---|---|
| Language | Go, `CGO_ENABLED=0` | Single binary, low memory, trivial cross-compiling |
| Discord | disgo | Gateway, interactions, and voice; supports a pluggable DAVE session |
| Voice encryption (DAVE) | dave-go | Pure Go. Fallback: godave (cgo) behind a build tag, only if dave-go fails |
| Audio extraction | yt-dlp + Deno | Deno is required for YouTube since late 2025 |
| Transcoding | ffmpeg → Opus in Ogg | Removes the need for libopus in Go |
| Ogg demux | pion `oggreader` | Pure Go |
| Catalog | Deezer public API | No key; provides rank and ISRC |
| Popularity | Last.fm `track.getInfo` listeners | Optional |
| Storage | SQLite via `modernc.org/sqlite` | Pure Go, single file |
| Config | env vars + `orpheus.env` (KEY=value) | Stdlib parsing, Docker-friendly |
| Logging | `log/slog` | Stdlib |
| Distribution | Local cross-compile script + Docker image | No CI dependency |

### 10.2 Repository layout

```
cmd/orpheus/            main: config, startup, subcommands (run, search)
internal/config/        env + orpheus.env loading
internal/setup/         first-run wizard, tool installer/updater
internal/bot/           disgo adapter: command registration, handlers, components, autocomplete
internal/search/        pipeline, normalization, scoring, golden test
internal/search/deezer/ Catalog implementation
internal/search/lastfm/ Popularity implementation
internal/audio/         yt-dlp AudioSearch + Streamer, ffmpeg args, Ogg demux
internal/player/        guild worker, queue, player state, idle timers
internal/store/         SQLite store, migrations
internal/clock/         Clock interface and fake
testdata/search/        golden.json, recorded API fixtures
scripts/                build.sh / build.ps1
Dockerfile, docker-compose.yml, orpheus.env.example, LICENSE (AGPL-3.0)
```

### 10.3 Key interfaces

```go
// internal/search
type Catalog interface {
    Search(ctx context.Context, query string, limit int) ([]CatalogTrack, error)
    Track(ctx context.Context, id string) (CatalogTrack, error) // for autocomplete picks
    ArtistTop(ctx context.Context, artist string, limit int) ([]CatalogTrack, error) // §7.1 step 3
}

type Popularity interface {
    Listeners(ctx context.Context, artist, title string) (int64, error)
    TrackArtists(ctx context.Context, query string, limit int) ([]string, error) // §7.1 step 3 hint
}

type AudioSearch interface {
    SearchSongs(ctx context.Context, query string, limit int) ([]AudioRef, error) // YouTube Music "Songs"
    SearchVideos(ctx context.Context, query string, limit int) ([]AudioRef, error) // regular YouTube
    Resolve(ctx context.Context, url string) (AudioRef, error)
    StreamURL(ctx context.Context, ref AudioRef) (string, error) // direct audio URL, "" if none
}

// internal/player
type Streamer interface {
    // Open starts extraction + transcoding and yields 20 ms Opus packets.
    Open(ctx context.Context, ref AudioRef) (OpusSource, error)
}

type OpusSource interface {
    NextPacket() ([]byte, error) // io.EOF at end of track
    Close() error
}

type Voice interface {
    Join(ctx context.Context, guildID, channelID snowflake.ID) (VoiceConn, error)
}

type VoiceConn interface {
    WriteOpus(packet []byte) error
    Disconnected() <-chan error
    Close(ctx context.Context) error
}

type Store interface {
    AddHistory(ctx context.Context, e HistoryEntry) error
    History(ctx context.Context, guildID snowflake.ID, offset, limit int) ([]HistoryEntry, error)
    GuildSettings(ctx context.Context, guildID snowflake.ID) (GuildSettings, error)
    SetGuildSettings(ctx context.Context, s GuildSettings) error
}

// internal/clock
type Clock interface {
    Now() time.Time
    AfterFunc(d time.Duration, f func()) Timer
}

// internal/setup
type TokenValidator interface {
    Validate(ctx context.Context, token string) (appID snowflake.ID, botName string, err error)
}

type ToolInstaller interface {
    Ensure(ctx context.Context) (Tools, error) // paths to yt-dlp, ffmpeg, deno
}
```

### 10.4 Fakes

- **Catalog (Deezer):** the fake returns CatalogTracks from `testdata/search/fixtures/deezer/<normalized-query>.json`, recorded from the real API by `go test ./internal/search -record`. An unknown query returns empty. The real client is tested against `httptest` serving the same fixtures.
- **Popularity (Last.fm):** the fake looks up listener counts from fixture files keyed by artist + title, returns 0 for unknown pairs, and can be set to return errors to test degradation. The real client is tested with `httptest`.
- **AudioSearch (yt-dlp):** the fake returns AudioRefs from recorded `yt-dlp --dump-json` fixtures keyed by query or URL. The real implementation's output parsing is tested on the same fixtures; it is run live only in the voice spike and manual checks. The native InnerTube client (`internal/youtube`, ADR 0001) is tested with `httptest` serving pruned InnerTube responses from `testdata/youtube/`, recorded by `go test ./internal/youtube -record`.
- **Streamer:** the fake yields N synthetic Opus packets (or a recorded fixture), then `io.EOF`. It can be set to fail after K packets or on Open.
- **Voice / VoiceConn (Discord voice):** the fake records written packets and join/close calls, and exposes a method to simulate a disconnect.
- **Discord gateway / interactions:** not faked as a whole. `internal/bot` stays a thin adapter that translates interactions into calls on `search` and `player`, which are tested directly through their interfaces. Handlers are tested with hand-built disgo interaction structs where practical; the rest is verified manually in a test server.
- **Clock:** the fake has manually advanced time that fires AfterFunc callbacks deterministically. It is used for idle/alone timeouts and the update schedule.
- **TokenValidator (Discord REST):** the fake accepts one configured token and returns a fixed app id; the real client is tested with `httptest`.
- **ToolInstaller (GitHub/ffmpeg downloads):** the fake returns fixed paths. The real installer is tested against `httptest` serving small fake archives, including a checksum mismatch case.
- **Store (SQLite):** not faked. Tests use a real `modernc.org/sqlite` database in `t.TempDir()`.
- **Filesystem:** not faked. Paths (data dir, tools dir, config file) are injected, and tests use `t.TempDir()`.

## 11. UI surfaces

**Discord**
- **Play reply:** embed with title, artist, duration, queue position, and the requester, plus a "Not this one?" button.
- **Choice menu:** select menu of up to 5 candidates ("Title — Artist (m:ss)"), expiring after 60 s.
- **Now-playing message:** embed with title, artist, progress, requester, the album cover as thumbnail (when the catalog has one; none for direct URLs), and Pause/Resume, Skip, Stop buttons. The "queued" reply shows the same cover. One per guild, edited on track change instead of re-posted. It stays the last message in its channel: a few seconds after the channel goes quiet below it (others' messages or replies to commands), it is posted again at the bottom and the old one deleted. This uses the non-privileged Guild Messages intent, reads no message content, and needs no permission beyond those in §7.6.
- **Queue view:** now playing + 10 entries per page, previous/next buttons, total duration.
- **History view:** 10 entries per page with pagination and a select menu to re-queue.
- **UX rules:**
  - Every reply is an embed, so it carries a color: purple by default, red for errors, green for success (queued, moved, removed, settings saved, playback controls). Only a select menu's prompt stays plain text.
  - Errors that only concern the caller are ephemeral.
  - A member refused by a permission rule gets an ephemeral reply naming the command and saying a server admin can change it.
  - Every reply is sent or deferred within 3 s.
  - Component interactions on stale messages reply ephemerally instead of failing silently.

**Terminal**
- **Setup wizard:** numbered steps, one at a time, plain language, no assumed Discord knowledge. Token input is masked.
- **Normal run:** concise `slog` logs; the startup line includes the invite URL.

## 12. Quality and testing

- **Unit tests:** normalization, variant detection, scoring, and queue move/swap edge cases (bounds, same index, single entry).
- **Golden search test:** `go test ./internal/search -run Golden` runs offline on recorded fixtures and prints first-pick accuracy. It fails below the current baseline, and below 90% from the MVP on. `-record` refreshes fixtures from the live APIs.
- **Player tests:** fake Streamer, Voice, Clock, and Store cover track transitions, skip-on-failure, retry, reconnect, idle/alone timeouts, panic recovery, and guild isolation.
- **Store tests:** real SQLite in a temp dir, covering migrations and history trimming.
- **Setup tests:** config precedence, wizard flow with scripted stdin and a fake validator, installer checksum handling.
- **Manual checklist** before each release: voice playback in a real server from the Windows exe and from Docker; wizard from scratch; autocomplete; Not-this-one.
- **Build check:** the build script produces all six targets with `CGO_ENABLED=0`.

## 13. Open questions

- Resolved 2026-11-01: dave-go (v0.5.1) works with disgo (v0.19.6). The voice spike (PLAN 0.2) completed the DAVE MLS handshake and played audible audio in a real channel, so no cgo fallback is needed. Still to watch: whether Discord keeps accepting it as DAVE evolves; godave behind a build tag remains the fallback.
- What are Deezer's API terms and rate limits (reportedly around 50 requests per 5 s per IP)? Blocks relying on Deezer as the only catalog and sizing the cache. Assumption: allowed for non-commercial use, with caching keeping usage low. Cache (PLAN 2.6): Deezer searches/tracks and Last.fm counts kept 24 h, at most 10,000 entries per cache.
- ~~Is shipping a public Last.fm key in open-source code within Last.fm's terms?~~ Resolved: no built-in key ships. Each host supplies their own, and search degrades to Deezer-only without one.
- Resolved 2026-11-02 (PLAN 2.7): weights tuned on recorded fixtures for the 45-query golden set, 96% first-pick accuracy (baseline 0.95). Text 1.0 (80% query words matched, 20% song-name words matched), Deezer rank 0.25 (linear to 1,000,000), Last.fm listeners 0.25 (relative to the search's most-listened candidate), variant penalty 0.5, confidence threshold 0.6 of the maximum score, runner-up margin 5%. Raising the listeners weight to 0.4 or 0.6 changed nothing. The owner approved dropping five golden entries: "aint no mountain high enough" (two original recordings, Marvin Gaye expected but Diana Ross has ~10× the listeners), "bésame mucho" (dozens of well-known versions), "yoru ni kakeru yoasobi" (romaji query, Deezer title only in Japanese), "levitating remix dababy" (the expected "(feat. DaBaby)" title has no "remix" word), and "midnight city m83 remix" (the query names no particular remix). The Nirvana unplugged entry now expects Deezer's title "About A Girl (Live)" from *MTV Unplugged In New York*. If Last.fm is slower than its timeout, listeners are left out of that search entirely, since relative counts from a partial set could favor a cover. Known misses, both shown as choices: Adele's "Someone Like You" (Deezer's search and Adele's top 100 both lack the original) and Daft Punk's "Alive 2007" for a "live" query (the album pun has no "live" word).
- Resolved 2026-11-05 (PLAN 3.4): Last.fm `track.getInfo` is asked for the exact Deezer artist name first, and with autocorrect only when that finds nothing. Autocorrect moved "Jason Derulo" to the near-empty "Jason Derülo" page (11k instead of 533k listeners), so bare titles like "trumpets" picked a less-known song. Golden set now 50 queries (five bare titles added), 48/50 on a full re-record; the same two known misses.
- Resolved 2026-11-01 (PLAN 2.3): ffmpeg comes from BtbN FFmpeg-Builds (`ffmpeg-master-latest-*-gpl`, verified against its `checksums.sha256`) on Windows and Linux; Linux builds are `.tar.xz`, read with the pure-Go `github.com/ulikunitz/xz`. macOS has no static source with checksums, so the installer asks the user to `brew install ffmpeg`. yt-dlp and Deno come from their GitHub latest releases (`SHA2-256SUMS`, `<asset>.sha256sum`).
- Resolved 2026-11-04 (PLAN 3.1): YouTube search and stream URLs come from a native InnerTube client in `internal/youtube` (`WEB_REMIX` song search, `WEB` video search, `VISIONOS` `/player` with plain URLs ffmpeg plays directly), with yt-dlp as the fallback. Measured: song search ~0.6 s, `/player` ~0.1 s, ffmpeg first audio ~0.3 s, against ~8 s through yt-dlp. See ADR 0001.
- Which golden-set queries (about 50: popular hits, typos, missing apostrophes, non-English titles, queries that ask for live/remix)? Blocks the golden test; drafted in the prototype for the owner to review.

## 14. Guidance for AI agents

Agent instructions live in [`AGENTS.md`](../AGENTS.md) (imported by `CLAUDE.md`), with area-specific
rules in `.claude/rules/`. If a rule there contradicts this spec, the spec wins and the rule should be fixed.

## 15. Glossary

- **Guild:** Discord's name for a server.
- **Guild worker:** the single goroutine that owns one guild's playback state.
- **Catalog:** a music metadata service (Deezer) used to identify the canonical recording.
- **Candidate:** a catalog track scored against a query.
- **Variant:** a non-studio version of a song (live, remix, cover, acoustic, karaoke, sped up, slowed, nightcore, instrumental, demo, a club/extended/DJ mix ("(Club Mix)"); "unplugged" counts as live). A remaster, a new or mono mix ("(2019 Mix)"; also stereo, original, radio, single, album mixes), or a radio edit is the studio recording, not a variant.
- **Confident / non-confident:** whether the best candidate cleared the threshold and margin. Confident results auto-play; non-confident results show choices.
- **Golden set:** the curated list of queries with expected results, used to measure search accuracy.
- **DAVE:** Discord's end-to-end encryption protocol for voice, mandatory since March 2026.
- **ISRC:** International Standard Recording Code, a unique ID per recording.
- **YouTube Music "Songs":** the YouTube Music search filter that returns official studio audio uploads.
- **Ephemeral:** a Discord reply visible only to the user who triggered it.
