# 0001. Native YouTube client, yt-dlp as the fallback

- **Status:** Accepted
- **Date:** 2026-11-04
- **PLAN task:** 3.1

## Context

`/play` takes ~11–12 s to first audio; other bots are near instant. Measured by hand during 3.1's planning,
most of it is yt-dlp: a process start costs ~1.3 s per call, a YouTube Music song search 4.5 s, and
`Streamer.Open` 3.8 s because yt-dlp extracts the same video a second time (re-downloading the watch page
and player JavaScript and starting Deno to solve its challenges). Deezer is ~0.75 s per call, Last.fm up
to 1.5 s. The build must stay pure Go (SPEC §5, §9) and every service sits behind its SPEC §10.3 interface.

## Measurements (PLAN 3.1 spike)

`go test ./internal/youtube -run Spike -record -v` (`internal/youtube/spike_test.go`), from Go with
`net/http`, no sign-in, one home connection, 2026-11-04. Client settings copied from yt-dlp 2026.10.26.

| Step | Time | Result |
|---|---|---|
| YouTube Music "Songs" search (`WEB_REMIX`) | 0.54–0.72 s | right first hit |
| Video search (`WEB`) | 0.84–1.10 s | works |
| `/player` `VISIONOS` | 76–106 ms | plain Opus URL (itag 251), no cipher, no `n` challenge |
| ffmpeg on the `VISIONOS` URL | ~300 ms to first Ogg bytes | 30 s of audio in 0.57 s (~50× real time, not throttled) |
| `VISIONOS` on 3 more videos (a video-search hit, "Trumpets", "Open Arms") | 88–103 ms + ~300 ms | all played |
| `/player` `IOS` | ~115 ms | plain URL, but fetching it returns 403 (likely needs a PO token) |
| `/player` `ANDROID_VR` | ~85 ms | `LOGIN_REQUIRED` "confirm you're not a bot" |
| `/player` `TVHTML5` (stale and current versions) | ~90 ms | "page needs to be reloaded" (needs the player JS signature timestamp) |
| `/player` `WEB`, `WEB_EMBEDDED_PLAYER` | ~100 ms | unavailable |

yt-dlp itself, on the same day, used `tv_samsung` and `visionos` and solved JS challenges in Deno.

## Options considered

1. **Keep yt-dlp only**, reuse the search's URL and prefetch. Pure Go, no new code to maintain, but every
   call pays a process start and a fresh extraction: several seconds per `/play` at best.
2. **Native InnerTube client, yt-dlp as the fallback.** Search and `/player` from Go, ffmpeg reads the URL
   directly. ~1 s of YouTube work per `/play` instead of ~8 s. We now track YouTube client changes
   ourselves; when ours breaks, yt-dlp (maintained daily) still plays.
3. **Lavalink (LavaPlayer) server** via disgolink. Fast because it stays running and caches player JS, but
   its YouTube source faces the same challenges (now usually via a remote cipher server running yt-dlp's
   solver in Deno, plus PO tokens or OAuth). Needs a JVM (300–500 MB RAM against the 100 MB target),
   breaks the single binary, drops `loudnorm`, and rewrites `internal/audio`, the voice adapter, and the
   worker's pump: a whole stage.
4. **Native client that solves the JS challenges** (a warm Deno running yt-dlp's EJS solver). Only needed
   if no client returns plain URLs; `VISIONOS` does today.

## Decision

Option 2. `internal/youtube` is a native InnerTube client: `WEB_REMIX` for YouTube Music song search, `WEB`
for video search, `VISIONOS` for `/player`, with ffmpeg playing the returned URL directly. yt-dlp stays the
fallback for every step. The package imports only `search` types so it can move to its own module later.
SPEC §9 Latency becomes under 1 s.

## Consequences

- Faster: the YouTube part of `/play` drops from ~8 s to ~1 s. Under 1 s overall still needs Deezer, voice
  join and the YouTube work to overlap, and autocomplete picks prepared in the background (PLAN 3.1d).
- We maintain InnerTube client names, versions and response parsing. When YouTube changes them, the
  fallback keeps playback working at yt-dlp speed; client settings are refreshed from yt-dlp's
  `extractor/youtube/_base.py` (`INNERTUBE_CLIENTS`).
- `VISIONOS` is a single point of failure for the fast path, and yt-dlp notes "made for kids" videos aren't
  available with it: those go to the fallback.
- Stream URLs expire (the `expire` parameter, ~6 h): a mid-stream retry must re-resolve (PLAN 3.1c).
- If YouTube stops giving plain URLs to every client (reports of SABR-only responses exist), reconsider
  option 4 before option 3.

## Note 2026-11-08 (PLAN 3.12): Orpheus fetches the URL, not ffmpeg

Real use on a PC with IPv6 addresses but no working IPv6 route: playback went from instant to a
10–20 s start with 2–10 s dropouts. ffmpeg (4.0.2 from PATH) fetched 60 s of audio in 7.5 s where Go
took 0.2 s, and a plain GET of a direct URL is throttled to ~32 KB/s (~2x real time) while any
`Range` header, even `bytes=0-`, gets 5–15 MB/s. So `internal/audio` now fetches the direct URL
with net/http and `Range` requests and pipes the bytes into ffmpeg's stdin (in memory, never to
disk). A dropped or stalled connection resumes at the byte offset reached, with bounded retries on
the Clock. ffmpeg no longer touches the network, so its version and network stack stop mattering
for this path.
