# Orpheus — Brief

- **Date:** 2026-10-31
- **One-liner:** An open-source, easily self-hosted Discord music bot whose main feature is search that actually finds the song you meant.

## Problem

Existing Discord music bots pass the query straight to YouTube search, which ranks videos, not songs. They play "Live" versions nobody asked for, and often miss very popular songs even when the exact title and artist are typed (e.g. "Don't stop believing journey" can return an unrelated song). Self-hosting the alternatives usually means juggling several services (Lavalink + JVM, Python environments) and following setup guides that assume you already know the Discord Developer Portal.

## Goals

1. The `/play` query picks the intended studio recording, measured by a test set of about 50 queries (≥90% correct first pick).
2. Self-hosting needs only a bot token: one Windows exe, a Linux/macOS binary, or a Docker image, and the bot downloads its own helper tools.
3. A first-run wizard walks a non-technical user through creating the Discord app, getting the token, setting intents, and inviting the bot.
4. Playback and queue are fully controlled through slash commands and Discord's interactive components (buttons, select menus, autocomplete).
5. The bot stays up: a failing track, source, or server never takes down the process or other servers' playback.
6. Release binaries build for every platform from the developer's own machine in seconds (no cgo, no CI dependency).

## Non-goals (for now)

- `/volume`: Discord's per-user volume covers it; loudness normalization replaces it.
- Web UI: everything happens in Discord and the terminal wizard.
- Restoring the queue after a restart.
- Public-scale hosting (sharding, multi-process, thousands of servers). The design shouldn't rule it out (see Key decisions), but nothing is built for it.
- Prefix commands, Spotify links, and playlist URLs in the MVP (planned right after it).

## Users and use

Self-hosters running one bot for a handful of servers, often just one (the author runs it on a single server). Some run it on a Windows PC by double-clicking an exe, others on a headless Linux box or a NAS via Docker. Server members use it casually while hanging out in voice, typing song names from memory rather than exact titles.

## Key decisions

| Decision | Why | Alternatives rejected |
|---|---|---|
| Resolve the song from a music catalog first, then find its audio | YouTube ranks videos, not songs; a catalog search knows what the canonical recording is and how popular it is | Querying YouTube directly (what existing bots do) |
| Deezer as the main catalog, Last.fm listener counts as a second popularity signal | Deezer needs no key and returns a popularity rank and the ISRC; Last.fm adds listener counts. The maintainer's Last.fm key ships built in, users can set their own, and search still works on Deezer alone if Last.fm fails | Spotify: popularity removed and Premium required for new dev-mode apps since Feb 2026; requiring every self-hoster to create a Spotify app is too much friction |
| Score candidates on word overlap + popularity, penalize live/remix/cover/karaoke/sped up/nightcore unless the query contains them | Directly targets the "random live version" failure | Trusting the catalog's own order |
| Find audio on YouTube Music "Songs" results first, matched on song length (±3 s), then fall back to regular YouTube | "Songs" results are the official studio uploads | Plain YouTube search only |
| `/play` autocomplete plus a "Not this one?" menu with the next 4 candidates | Lets users fix a wrong pick in one click; autocomplete lets them choose the exact track as they type | Search-only with no correction path |
| Go with disgo | disgo supports DAVE (Discord's voice encryption, required since March 2026); Go gives a single small binary with low memory | discordgo (no confirmed DAVE support); Node/discord.js (heavier to package as an exe); Lavalink (needs a JVM and a second 300–500 MB process, which breaks the single-exe goal) |
| No cgo: dave-go for DAVE, ffmpeg encodes Opus, `modernc.org/sqlite` | Cross-compiles every platform locally in seconds; cgo Windows builds on free-tier CI take 20+ minutes | godave + libopus (cgo). godave stays as a fallback behind disgo's pluggable DAVE option if dave-go fails |
| Stream audio straight through ffmpeg, never pre-download to files | No wait before each song, no disk use | Download-then-play with DCA files (the original plan) |
| yt-dlp (+ Deno + ffmpeg) for audio, auto-downloaded on first run and kept updated | yt-dlp is the most actively maintained YouTube tool and supports many other sites for free; it needs Deno for YouTube since late 2025 | Writing our own YouTube extractor |
| One worker per server owning its player and queue; no shared mutable state | Isolates failures between servers, and keeps sharding possible later without a rewrite | A global player manager |
| Loudness normalization instead of volume control | Songs play at a consistent level, so nobody needs to adjust volume | `/volume` command |
| Live queue in memory; history and per-server settings in SQLite | Queue restore isn't needed; SQLite keeps it a single file with no server | Postgres or Redis (more setup for self-hosters) |
| Terminal setup wizard on first run; README with screenshots for Docker | Discord's API can't create apps, so setup must be guided either way; a terminal wizard needs no web UI | A local web setup page |
| AGPL-3.0 license | Author's choice | — |

## Stack

- **Language:** Go, `CGO_ENABLED=0`, so it cross-compiles locally.
- **Discord:** disgo (gateway, interactions, voice) with dave-go for DAVE.
- **Audio:** yt-dlp → ffmpeg (Opus in Ogg, loudness normalization) → Ogg demuxing in Go (pion's oggreader) → disgo voice.
- **Storage:** SQLite via `modernc.org/sqlite` for history and settings.
- **Distribution:** standalone binaries (Windows exe, Linux, macOS, amd64/arm64) and a Docker image containing ffmpeg, yt-dlp and Deno.

## External dependencies

- Discord API, gateway, and voice (with DAVE).
- Deezer public search API.
- Last.fm API (optional; maintainer's key built in, user can override).
- YouTube / YouTube Music, via yt-dlp.
- yt-dlp, Deno, and ffmpeg binaries, downloaded on first run (bundled in Docker).

## Principles

- Search picks the studio recording unless the query asks for something else (live, remix, cover, etc.).
- A wrong pick is always one click from fixed.
- Setup needs a token and nothing else; every other setting has a working default.
- One server's failure never affects another server or crashes the process; a failing track is skipped with a message, not a hang.
- Everything is done through slash commands and Discord components; no web UI.
- Optional services (Last.fm) improve results but are never required.
- Builds must not require cloud CI.

## Open questions

- Does dave-go work with disgo today and stay accepted by Discord? Blocks the no-cgo decision; the first task is a spike that joins a voice channel and plays one file.
- Are Deezer's API terms and rate limits OK for this use? Blocks relying on Deezer as the only catalog.
- Is shipping a public Last.fm key in open-source code within Last.fm's terms, and what happens when others abuse it? Blocks the built-in default key; the fallback is requiring users to supply their own.
- What score threshold counts as "no good match" (show choices instead of auto-playing)? Blocks final search behavior; tune it against the test set.

## Scope guardrail

The MVP is done when one bot runs in one server, from both the Windows exe and Docker, with only a token configured, and:
- `/play` (with autocomplete and the "Not this one?" menu), pause, stop, skip, queue, queue move, queue swap, and history all work;
- the search test set (about 50 queries) passes at ≥90% correct first pick;
- the first-run wizard takes a new user from nothing to the bot in their server.
