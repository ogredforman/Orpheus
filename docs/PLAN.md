# Orpheus — Implementation Plan

> Companion to [`SPEC.md`](./SPEC.md). The spec defines *what* and *why*; this plan defines *order*,
> *scope per stage*, and *exit criteria*. Each stage ends in a runnable, usable state. Don't pull
> later-stage work forward.

**Current stage: Stage 3 — Refinement (driven by real use)**

Task IDs are `<stage>.<task>` (e.g. `1.5`). A stage inserted between two others gets a dotted ID
(Stage `1.5`, tasks `1.5.1`, ...), and a task inserted after another gets a letter (`1.5.13b`).
Tick tasks `[x]` as they're finished.
`/devflow:next-task` picks the first unchecked task in the current stage; `/devflow:park` adds ideas
to the Parked section at the bottom.

## Background

- Orpheus is an open-source (AGPL-3.0) Discord music bot, built to be self-hosted with nothing but a bot token: a Windows exe, a Linux/macOS binary, or a Docker image.
- The motivation is search. Existing bots trust YouTube's video ranking and play live versions or unrelated songs. Orpheus identifies the canonical recording first (Deezer, plus Last.fm listener counts as a popularity signal), penalizes variants the query didn't ask for, then finds that recording's audio on YouTube Music.
- Wrong picks are one click from fixed: `/play` autocomplete, a "Not this one?" menu, and a choice menu when search isn't confident.
- Stack: Go with `CGO_ENABLED=0`, so every platform builds locally in seconds with no CI dependency. It uses disgo, with dave-go for DAVE (Discord's voice encryption, mandatory since March 2026), and yt-dlp + Deno + ffmpeg for audio (downloaded automatically, never stored to disk). SQLite via `modernc.org/sqlite` holds history and settings.
- One goroutine per guild owns its playback state. This keeps failures contained and leaves sharding possible later.
- Out of scope for now: `/volume` (replaced by loudness normalization), web UI, queue restore after restart, public-scale hosting. (DJ roles and command permissions moved to 3.11.)
- MVP guardrail: one bot in one server, from the Windows exe and from Docker, with only a token configured. All playback, queue, and history commands work, the setup wizard works from scratch, and the search golden set passes at ≥90% first pick.

---

## Stage 0 — Foundations

**Goal:** an empty but correctly wired app that builds, runs, and tests on every target platform.

- [x] **0.1** Initialize the project and repo layout (SPEC §10.2): move `cmd/main.go` to `cmd/orpheus/`, delete the old `internal/api`, `internal/media`, `internal/workers`, and `internal/orpheus.go` stubs, and add the AGPL-3.0 `LICENSE`, `.gitignore`, and `git init`. The commands AGENTS.md will list are: build `go build ./...`, test `go test ./...`, lint `go vet ./...` plus `gofmt -l .` (must print nothing), and release build `scripts/build.ps1` / `scripts/build.sh` (stubbed here, completed in 2.20). Verify `CGO_ENABLED=0 GOOS=windows go build ./...` and the same for linux and darwin.
- [x] **0.2** Spike real voice as a go/no-go on dave-go (SPEC §8 Audio [P], §13): `cmd/voicespike` connects with disgo + dave-go, joins a given voice channel, and plays one URL through yt-dlp → ffmpeg (Opus in Ogg) → pion oggreader. Done when audio is heard in a real channel. If dave-go fails, record the result and switch the plan to godave behind a build tag before continuing.
- [x] **0.3** Add config loading from env vars and `orpheus.env` with env winning (SPEC §7.5 step 1, §10.1), plus a stdlib KEY=value parser, `orpheus.env.example`, and tests for precedence, comments, and quoting. The token must never appear in logs or errors.
- [x] **0.4** Declare the domain types (SPEC §6.1) and the interfaces from SPEC §10.3 in their packages (declarations only), plus `internal/clock` with the real Clock. Start `docs/CODEMAP.md` from the devflow template, describing the packages and wiring so far.

**Exit criteria:**
- `go build ./...`, `go test ./...`, and `go vet ./...` pass, and `gofmt -l .` prints nothing.
- `CGO_ENABLED=0` builds succeed for windows, linux, and darwin.
- The voice spike played audible audio in a real Discord channel (or the DAVE fallback decision is recorded in SPEC/PLAN).
- `docs/CODEMAP.md` exists.

---

## Stage 1 — Prototype (fakes, no real external dependencies)

**Goal:** the complete core loop working end to end, with every external dependency replaced by a
deterministic fake. Validates the data model, architecture, and UI before real integrations add cost
and unpredictability.

- [x] **1.1** Build the fakes from SPEC §10.4 for Catalog, Popularity, AudioSearch, Streamer, Voice/VoiceConn, Clock, TokenValidator, and ToolInstaller. Define the fixture file format under `testdata/search/fixtures/`, with a few hand-written Deezer, Last.fm, and yt-dlp fixtures. Test each fake's documented behavior, including error injection.
- [x] **1.2** Implement query normalization and variant detection (SPEC §7.1 step 2, §5 "Studio recording by default"), with table tests for apostrophes, Unicode, punctuation, trailing-letter forms ("believin'"/"believing"), and each variant word.
- [x] **1.3** Implement text scoring, total scoring with log-scaled Deezer rank and Last.fm listeners, the variant penalty, and the confidence threshold/margin check, with weights in one place (SPEC §7.1 steps 4, 6, 7; §13 starting values). Include table tests showing a studio track beats its live version unless the query says "live".
- [x] **1.4** Implement the search pipeline over the interfaces (SPEC §7.1 steps 1, 3, 5, 8–10): the URL path, Deezer candidates, concurrent Last.fm lookups with timeout, YouTube Music-first audio matching with ±3 s duration, YouTube fallback, next-candidate retry, and the catalog-miss fallback. Test every branch with the fakes, including Last.fm failing (search still succeeds).
- [x] **1.5** Add the `orpheus search "<query>"` subcommand (SPEC §8 Search [P]), printing ranked candidates with score breakdowns, the confident flag, and the chosen AudioRef. Wire it to the fakes via a `-fake` flag in this stage, with a test on a fixture query.
- [x] **1.6** Draft the golden set `testdata/search/golden.json` (about 50 queries with expected artist + title: popular hits, typos, missing apostrophes, non-English titles, explicit live/remix requests) for owner review, and add the `-run Golden` test that reports first-pick accuracy and fails below a stored baseline (SPEC §8 Search [P], §12). Queries without fixtures yet are reported as skipped.

**Exit criteria:**
- `orpheus search -fake "<query>"` returns the expected track with a score breakdown for the hand-written fixture queries.
- The golden test runs and prints first-pick accuracy over the queries that have fixtures.
- All tests pass.

---

## Stage 2 — MVP (real integrations, actually usable)

**Goal:** swap fakes for real integrations, with just enough polish that the owner uses it for real.

### Real search

- [x] **2.1** Implement the real Deezer Catalog client (search + track by id) and the `-record` mode that saves live responses as fixtures (SPEC §10.3, §10.4, §12), tested against `httptest` serving fixtures.
- [x] **2.2** Implement the real Last.fm Popularity client, with the built-in maintainer key overridable by `ORPHEUS_LASTFM_KEY` (SPEC §8 Setup [M]), tested with `httptest`, including missing-track and error responses.
- [x] **2.3** Implement the ToolInstaller (SPEC §7.5 steps 3–4, §8 Setup [M], §9 Supply chain): prefer PATH, otherwise download yt-dlp, ffmpeg, and Deno for the current OS/arch into the tools dir with checksum verification, and run the 24 h yt-dlp update loop on the Clock. Test against `httptest` archives, including a checksum mismatch.
- [x] **2.4** Implement the real yt-dlp AudioSearch: YouTube Music "Songs" search, YouTube search, and URL Resolve via `--dump-json` (SPEC §7.1 steps 8–9, §8 Search [M] direct URLs). Unit-test the parsing on recorded fixtures.
- [x] **2.5** Implement the real Streamer: yt-dlp piped to ffmpeg with EBU R128 loudness normalization and Opus-in-Ogg output, demuxed by pion oggreader into 20 ms packets, with child processes killed on Close and context cancel (SPEC §7.4 step 2, §8 Audio [M]). Test the packet reading on a small committed Ogg file and the ffmpeg argument building.
- [x] **2.6** Add in-memory TTL caches around Catalog and Popularity (SPEC §8 Search [M]), tested with the fake Clock.
- [x] **2.6b** Add candidates from likely artists' top tracks (`Catalog.ArtistTop`, Last.fm `Popularity.TrackArtists` hint), because Deezer's search leaves out some originals of major hits (SPEC §7.1 step 3, §10.3). Found in 2.7.
- [x] **2.7** Record fixtures for the whole golden set with `-record`, tune the weights, threshold, and margin until first-pick accuracy is ≥90%, raise the stored baseline (SPEC §3 goal 1, §8 Search [M], §13). Record the final weights in SPEC §13.
- [x] **2.7b** Switch `orpheus search` to the real clients by default (Deezer, Last.fm with `ORPHEUS_LASTFM_KEY`, yt-dlp from PATH or the tools dir), keeping `-fake` (SPEC §8 Search [P]).

### Playback

- [x] **2.8** Implement the SQLite Store with migrations, history (add, paginate, trim to 500 per guild), and guild settings (SPEC §6, §8 Persistence [M]), tested on a temp-dir database.
- [x] **2.9** Implement the queue (enqueue, replace in place, move, swap with 1-based validation) and the guild worker's playback loop: command channel, track transitions, history writes, retry-once with a fresh URL, then skip with a message (SPEC §7.4 steps 1–4). Test with the fake Streamer, Voice, and Store.
- [x] **2.10** Add worker resilience: voice reconnect with backoff (3 tries), panic recovery and recreation, alone/idle timeouts read from GuildSettings with SPEC defaults, and a guild-isolation test where one guild's failure doesn't interrupt another (SPEC §7.4 steps 5–7, §9 Resilience). Test with the fake Clock and Voice.
- [x] **2.11** Implement the real Voice adapter on disgo + dave-go from the 0.2 spike, replacing the fake in production wiring, and delete `cmd/voicespike` (SPEC §10.1, §10.3).

### Discord

- [x] **2.12** Build the bot adapter's startup and shutdown (SPEC §7.5 steps 2, 5, 6): gateway connect, global slash-command registration, worker-per-guild dispatch, the invite URL in the startup log, and clean exit within 10 s on SIGINT/SIGTERM. Exit with README guidance when there's no token and no TTY. Wire the 2.11 voice adapter: `bot.DaveOption()` in `disgo.New`, `Voice{Manager, Clock, UserID: client.ID()}`, and `Voice.OnVoiceStateUpdate` as an event listener.
- [x] **2.13** Implement `/play`: voice-channel checks, defer, search, enqueue, the confident reply embed, and the non-confident 5-choice select menu with 60 s expiry (SPEC §7.2, §11). Test the handler logic with the fakes.
- [x] **2.13b** Cut `/play` latency from slow song search: `audio.YtDlp.SearchSongs` fully extracts each YouTube Music result (~1.9 s apiece, ~9 s at `audioLimit = 5`). Lower the songs limit, or change `AudioSearch` (SPEC §10.3, plan mode) to stop at the first matching result; check the golden test and pipeline tests still pass (SPEC §9 Latency).
- [x] **2.14** Add `/play` autocomplete from Deezer: up to 25 "Title — Artist (m:ss)" entries with `dz:<id>` values, a 2.5 s budget that returns empty on timeout, and exact resolution of `dz:` picks (SPEC §7.2 step 3, §8 Commands [M], §9 Latency).
- [x] **2.15** Add the "Not this one?" button and alternatives menu, with in-place replacement, restarting the current track, and a stale-entry message (SPEC §7.3).
- [x] **2.16** Add `/pause`, `/resume`, `/skip`, `/stop`, and the per-guild now-playing message with Pause/Resume, Skip, and Stop buttons, edited on track change. Users outside the bot's channel get ephemeral errors (SPEC §8 Commands [M], §11).
- [x] **2.16b** Report an empty voice channel to the player: on voice-state updates, call `Worker.SetAlone` when the bot's channel has no non-bot users (or regains one), so the alone-timeout fires (SPEC §7.4 step 7). Test the counting logic without disgo.
- [x] **2.17** Add the `/queue` view (now playing + 10 per page, prev/next buttons, total duration) and `/queue move` and `/queue swap` with clear validation errors (SPEC §8 Commands [M], §11).
- [x] **2.17b** Review follow-ups for 2.17: `internal/bot/queue.go:onQueue` calls `showQueue` before every move/swap and discards it (extra worker round-trip, spurious warning log); only read the queue for `show`.
- [x] **2.18** Add `/history` (10 per page, pagination, select menu to re-queue) and `/settings timeouts <alone> <idle>` to set the per-guild overrides (SPEC §8 Commands [M], §8 Audio [M]).
- [x] **2.18b** Review follow-ups for 2.18: `internal/bot/history.go:setTimeouts` writes a whole `GuildSettings` row, so a future settings field would be reset by `/settings timeouts` (read-modify-write once there's a third field).

### Setup and distribution

- [x] **2.19** Implement the real TokenValidator and the setup wizard: step-by-step Developer Portal walkthrough, opening the browser, masked token input with validation and re-prompt, optional Last.fm key, `orpheus.env` written owner-only, and the invite URL with the required scopes and permissions (SPEC §7.6, §8 Setup [M]). Test with scripted stdin and the fake validator.
- [x] **2.20** Complete `scripts/build.ps1` and `scripts/build.sh` (6 targets, `CGO_ENABLED=0`, under 2 min), the Dockerfile with ffmpeg, yt-dlp, and Deno bundled, and `docker-compose.yml` with a `/data` volume (SPEC §8 Setup [M], §9 Portability, Build time).
- [x] **2.20b** Review follow-ups for 2.20: `docker-compose.yml:1` a missing token makes the container restart in a loop, so tell users to check `docker compose logs`; `Dockerfile:16` yt-dlp comes from `releases/latest`, so image builds are not reproducible (pin a version if that matters)
- [x] **2.21** Write the README: what Orpheus is, quick start for the exe and Docker, a Developer Portal walkthrough for Docker users (screenshots in 4.2), the config reference, and getting your own Last.fm key (SPEC §8 Setup [M]).
- [x] **2.21b** Review follow-ups for 2.21: `docker-compose.yml:1` tells Docker users to copy `orpheus.env.example`, whose empty `ORPHEUS_DATA_DIR=`/`ORPHEUS_TOOLS_DIR=` reach the container as empty strings, override the Dockerfile `ENV` (`/data`, `/opt/orpheus/tools`), and make `config.Load` fall back to `data`/`data/tools` (bundled yt-dlp ignored); comment out the optional keys in the example or fix the compose comment; `README.md:18` the "releases page" only exists after 4.1, and the clone URL is a placeholder

**Exit criteria:**
- Every MVP scope guardrail item is met: the bot runs from the Windows exe and from Docker with only a token; `/play` with autocomplete and "Not this one?", pause/resume, stop, skip, queue, queue move, queue swap, and history all work in a real server; the wizard takes a new user from nothing to the bot in their server.
- The golden test passes at ≥90% first-pick accuracy.
- The owner has tried it in their server and is satisfied it works.

---

## Stage 3 — Refinement (driven by real use)

**Goal:** fix what real use revealed. Tasks come from `docs/USAGE-FEEDBACK.md` (the owner's first
real-server session, run from the exe before 2.21b), ordered fixes, then improvements, then new features.

### Fixes

- [x] **3.1** Spike a native YouTube client (timeboxed). Done: `VISIONOS` gives plain, unthrottled URLs without signing in; numbers and decision in ADR 0001. Target: `/play` to first audio in under 1 s, where other bots are near instant and Orpheus takes ~11–12 s today. Numbers from 3.1's planning (this machine, by hand): yt-dlp process start ~1.3 s per call, YouTube Music song search 4.5 s, `Streamer.Open` 3.8 s (yt-dlp extracts the same video a second time), Deezer ~0.75 s per call, Last.fm up to 1.5 s, voice join not measured. One InnerTube `/player` request took 296 ms but YouTube refused it with "Sign in to confirm you're not a bot", maybe because earlier test runs flagged the IP; wait a few hours before testing again. Prove from Go, with live calls only behind `-record`, that YouTube Music search and a playable audio URL work: time each request, check ffmpeg plays the URL directly, and find which InnerTube clients (e.g. ANDROID_VR, TV, WEB) work without signing in. Output: the numbers, an ADR (native YouTube client in `internal/youtube` with yt-dlp kept as the fallback, built here and splittable into its own module later), and SPEC §9 Latency set to under 1 s. If no client works without signing in, stop and go back to the yt-dlp plan (reuse the search's stream URL, join voice in parallel, prepare autocomplete picks in the background).
- [x] **3.1e** Review follow-ups for 3.1: `internal/youtube/spike_test.go:236` pass only when `VISIONOS` (`spikeClients[0]`) plays, and `t.Errorf` on the extra-video failures, so a rerun can check ADR 0001 (moot if 3.1b replaces the spike first).
- [x] **3.1b** Add `internal/youtube`: an InnerTube client for YouTube Music song search (`WEB_REMIX`), video search (`WEB`), and stream URLs (`VISIONOS` `/player`, ADR 0001), replacing the 3.1 spike test, implementing `AudioSearch` behind the SPEC §10.3 interfaces, with no other Orpheus imports beyond `search` types so it can move to its own module. Fixture-backed fake and `-record` tests; wire it ahead of yt-dlp, which stays the fallback when it fails (SPEC §7.1 step 8, §10.3, §10.4). Plan mode if `AudioRef` (SPEC §6) gains a stream URL field.
- [x] **3.1f** Review follow-ups for 3.1b: `internal/search/fallback.go:65` non-YouTube URLs in `Resolve` log a Warn on every SoundCloud/Bandcamp link (have `youtube.Client` return a shared `search` sentinel for unsupported URLs and log those at Debug); `internal/youtube/client.go:144` `StreamURL` has no caller until 3.1c wires it; `internal/youtube/client.go:199` `LOGIN_REQUIRED` drops the visitor id but doesn't retry the failed call once with a fresh one. Done: shared `search.ErrUnsupportedURL` logged at Debug, one `/player` retry with a fresh visitor id; `StreamURL` gets its caller in 3.1c.
- [x] **3.1g** Review follow-ups for 3.1f: `internal/youtube/client_test.go:131` the "fresh id" case still runs with `FAKEVISITOR` cached, so the no-retry path for a freshly fetched id is untested (clear `c.visitor` first, or count `visitor_id`/`player` requests); `internal/youtube/client.go:196` a sign-in-only video costs an extra `visitor_id` + `player` pair on every attempt, since the retry leaves a fresh id cached (optional: skip the retry when the cached id was itself just fetched). Done: request-count table test covers the fresh-id path. Second item declined: a "just fetched" flag either sticks on a stale id or needs a Clock expiry, to save one request pair on videos that fail anyway.
- [x] **3.1c** Play the stream URL from search directly through ffmpeg (no second extraction) and fall back to the yt-dlp pipe when it fails before the Ogg header (expired, 403, unsupported protocol); a mid-stream retry re-resolves (SPEC §7.4 steps 2 and 4, §9 Latency). Done: `AudioRef.Stream` filled by `FindAudio` and `youtube.Resolve` via the new `AudioSearch.StreamURL`; the timing logs moved to 3.1h.
- [x] **3.1i** Review follow-ups for 3.1c: `internal/audio/stream.go:50` `streamURLs` redacts only `http(s)://` URLs from ffmpeg errors on a direct stream; match `\w+://\S+` (or drop the message) so a `tcp://` host never shows.
- [x] **3.1h** Add timing logs: one Info line per `/play` (search, enqueue/join, first audio) and Debug lines per search step (Deezer, artist top tracks, Last.fm, audio search, stream URL) (SPEC §9 Latency). Plan: the bot puts the request time on the ctx it passes to `Enqueue`; the worker logs the line when it writes that entry's first packet; `Searcher` gets a `Log` field.
- [x] **3.1j** Review follow-ups for 3.1h: `internal/player/worker.go:455` the first-packet timing check reads `g.nowPlaying.ID` relying on `g.play != nil` implying `nowPlaying` is set; add a `g.nowPlaying != nil` guard or a comment.
- [x] **3.1d** Join voice while the search runs instead of after it, and when autocomplete returns suggestions, find the top one's audio and stream URL in the background (cached briefly by catalog id), so picking it plays at once. Bound and cancel the background work, and test with the fakes and Clock (SPEC §7.2 step 3, §7.4, §9 Latency). Plan mode (worker concurrency). Done: `Worker.Join` runs alongside the search; the prefetch is kept one per user (not by catalog id) for 2 min, cancelled when that user's top suggestion changes, and reuses `Search("dz:<id>")`. After a failed search the bot stays in voice until the idle timeout.
- [x] **3.1k** Review follow-ups for 3.1d: `internal/bot/play_test.go` `TestPlayErrors` no longer checks voice after a failed search; add a test that the early join is left by the idle timeout; `internal/bot/prefetch.go` after shutdown, cancelled entries stay in the map until their TTL timer fires (harmless). Done: `TestPlayErrors` checks the early join and the idle-timeout leave. Prefetch item declined: entries are already cancelled and their TTL timers clear them while the process exits.
- [x] **3.2** Remove the 2–3 s gap between tracks, both on `/skip` and when a song ends: while a track plays, have the worker resolve and open the next entry's stream so the switch only swaps the packet source. Throw the prepared stream away if the queue changes (move, swap, replace, remove, stop), and Close it so no child process is left running. Test with the fake Streamer and Clock (SPEC §7.4, §9 Latency). Plan mode (worker concurrency).
- [x] **3.2a** Review follow-ups for 3.2: `internal/player/worker.go` (`prepare`) the prepared stream sits idle for the whole current track and its direct URL or connection may lapse on long tracks (the retry re-resolves, but the gap comes back); measure it on real use and either document the limit in SPEC §7.4 or open the next stream only near the end of the current track. Done (not measured on real use): limit documented in SPEC §7.4 step 3 (ffmpeg reconnect and yt-dlp retries cover a dropped connection); opening near the end parked.
- [x] **3.2b** Review follow-ups for 3.2a: `docs/SPEC.md` §7.4 step 3 "direct URLs outlive any track" overclaims (they expire after ~6 h; say "stay valid far longer than a track" or drop it); `docs/SPEC.md` §7.4 step 3 the added sentence is long and names a log string (cut to the limit and the step 4 fallback, keep the log name in Parked); `docs/PLAN.md` 3.2a Done note doesn't say it wasn't measured.
- [x] **3.3** After a skip, the next track gets no now-playing message. Reproduce it with the fakes first (`/skip` and the Skip button, then a natural end), find why `EventStarted` doesn't reach the channel (event coalescing in `nowPlaying.flush`, the skip path, or the message being edited far up the channel where nobody sees it), and fix it (SPEC §8 now-playing message). If the only cause is the edit being out of sight, say so and leave it to 3.9. Result: not a lost event. Skips edit the message in place: /skip and the button verified with the fakes in `TestNowPlayingAfterSkip`, a natural end by the player tests; it is just far up the channel. Left to 3.9.
- [x] **3.4** Fix the search misses from real use. Each is a bare title where a less-known song with the same title beats the well-known one: "it girl" (got Aliyah's Interlude, meant Jason Derulo), "trumpets" (got _BY.ALEXANDER, meant Jason Derulo), "ninja" (got Soprano, meant Young Thug), "open arms" (got SZA's "Open Arms (feat. Travis Scott)", meant Journey), "bonfire" (got KSHMR, meant Childish Gambino or Knife Party). Add them to `testdata/search/golden.json` with `-record`, then tune until they pass without lowering the baseline (SPEC §5 "Studio recording by default", §12, §13). A golden entry holds one expected artist, so for "bonfire" either let an entry accept several artists or expect Childish Gambino. Plan mode (search scoring).
- [x] **3.4a** Review follow-ups for 3.4: `docs/CODEMAP.md:32` lastfm line should say "exact name first, autocorrect only if that finds nothing" (optionally SPEC §7.1 step 5 too); `internal/search/lastfm/client_test.go` "typo" case should assert the second (autocorrect) request was made.
- [x] **3.5** Treat "mix" in parentheses or brackets as a variant: "Cupid's Chokehold" played the "(Club Mix)". `DetectVariants` only sees tokens after punctuation is stripped, so "(Club Mix)", "[Extended Mix]", etc. never count. Detect a bracketed part of a candidate title containing "mix" before stripping, keep a bare "mix" (e.g. "Mix Tape") as an ordinary word, and allow mixes when the query says "mix". Add "cupids chokehold" to the golden set and the cases to `normalize_test.go` (SPEC §5 "Studio recording by default", §7.1). Plan mode (search scoring). Done: "mix" counts unless a year or mono/stereo/original/radio/single/album comes before it; the existing qualifier-only check covers "Mix Tape" and "Little Mix", so no bracket pass was needed. `splitTitle` also splits at " / " so Deezer's "Cupid's Chokehold / Breakfast in America" gets its Last.fm listeners.
- [x] **3.5a** Review follow-ups for 3.5: `internal/search/pipeline.go:440` the catalog-miss fallback checks variants across the whole video title without subtracting song name/artist, so "Little Mix - Black Magic" now takes the mix penalty for "black magic" (subtract like `score.go:146` or note the limit; add a test); `internal/search/score.go:192` the " / " split makes a title like "Love / Hate" read as song "Love" (same `songKey` as "Love").
- [x] **3.5b** Review follow-ups for 3.5a: `internal/search/pipeline.go:443` the fallback drops variants in everything before the first " - ", so a "Song (Live) - Artist" video loses its "live" (regression from 3.5a); keep a leading-segment variant unless the uploader holds it too, and add a fallback test for that shape.
- [x] **3.6** Make autocomplete and `/play` rank the same way. Today `Searcher.Suggest` returns Deezer's raw order, while `Search` scores candidates (variant penalties, Last.fm, artist top tracks), so the first suggestion can differ from what a typed query plays ("Cupid's Chokehold": studio version first in the list, Club Mix played). Rank suggestions with the same candidates and scorer as `Search`, within the 2.5 s autocomplete budget; if scoring can't finish in time (Last.fm is the slow part), propose in plan mode how to keep the two in step (e.g. cached popularity only, scored the same way in both). Test that the top suggestion and the confident pick match on the golden fixtures, including "ninja", "open arms", and "bonfire" (3.4 found `/play` already picks these right with Last.fm, so their real-use misses came from the autocomplete order) (SPEC §7.1, §7.2 step 3, §9 Latency). Plan mode (search scoring).
- [x] **3.6a** Review follow-ups for 3.6: `internal/search/pipeline_test.go` `TestSuggestLastfmTimeout` advances past `popularityTimeout` too, so it doesn't prove `suggestBudget` cuts in (block `TrackArtists` in the fake, or reword the comment to cover only the degraded ranking); `internal/search/pipeline.go` `Suggest` doc: note it can return more than 25 tracks (artist expansion), callers cap.

### Improvements

- [x] **3.7** Color every embed: purple by default, red for errors, green for success (queued, moved, removed, settings saved). Turn plain-text error and confirmation replies into embeds so they get a color too, from one shared helper in `internal/bot` (SPEC §11).
- [x] **3.7a** Review follow-ups for 3.7: `internal/bot/nowplaying.go:79` the skipped-song notice builds its red embed by hand; add a non-ephemeral `textCreate` helper in `embed.go` and use it there and in `npText` if a third caller appears; PLAN 3.7 lists only "queued, moved, removed, settings saved" as green, but playback-control confirmations are green too (SPEC §11 says so), so decide if that is right. Done: `textCreate` now backs `ephemeral`, `npText`, and the skipped notice; playback controls stay green as SPEC §11 says.
- [x] **3.8** Show album art in the queued reply and the now-playing message: add the cover URL to `CatalogTrack` from Deezer's `album.cover_medium`/`cover_big`, show it as the embed thumbnail, and leave it out for direct URLs. Update the Deezer fixtures and parsing tests (SPEC §6, §10.3, §11). Plan mode (domain type). Done: only `cover_medium` is kept (a thumbnail shows ~80 px); the parsing tests' inline fixtures carry it, and the recorded fixtures get it on the next `-record` (the fixture shape keeps it).
- [x] **3.9** Keep the now-playing message at the bottom of the channel where the bot was first used in this session: when anyone else posts there, delete the message and post it again below, debounced (wait a few seconds after the last message) so a busy chat doesn't hit Discord rate limits. Needs the non-privileged `GuildMessages` intent and nothing from message content. Update SPEC §8 and §11 (now-playing message), and check the invite permissions in SPEC §7.6 still cover it.

### New features

- [x] **3.9a** Review follow-ups for 3.9: `internal/bot/nowplaying.go` `onMessage` a late gateway event for a message older than the now-playing one still arms a needless re-post; skip it by comparing snowflake IDs (`msg < g.msg`) if it shows up in practice.
- [x] **3.10** Add `/queue remove <position>`: 1-based, validated with the same clear errors as move and swap, replying with what was removed. The playing track isn't in the queue (use `/skip`). Move it from [L] to [M] in SPEC §8 (SPEC §7.4, §8 Commands, §11).
- [x] **3.11** Add per-user and per-role command permissions. Every settings command (`/settings ...`, including the new `/settings permissions`) is limited to members with Administrator or Manage Server. Playback, queue, and history commands stay open to everyone by default; an admin can limit a command (or group) to chosen roles, take it away from chosen roles, or take it away from chosen users. Needs a SPEC change first: drop "DJ roles or command permissions" from §4 Non-goals, move it to [M] in §8, add the stored rules to §6, and write an ADR on the model (command groups, how a user deny, role deny, and role allow-list combine). Store the rules in a new migration; denied users get an ephemeral plain-language reply (SPEC §11). Plan mode (domain types). Done: rules, the check on every command and acting button/menu, and admin-only `/settings`; editing the rules is 3.11b.
- [x] **3.11a** Review follow-ups for 3.11: `internal/bot/perms.go:93` the denial reply points at `/settings permissions`, which only exists after 3.11b (fine once 3.11b lands; otherwise drop the pointer); `internal/bot/bot.go:95,121` `gate` reads SQLite with no timeout (a short deadline on the Clock would keep a wedged database from stalling the listener).
- [x] **3.11b** Add `/settings permissions` (a subcommand group): `allow <command> <role>`, `deny <command> <role or user>` (mentionable), `clear <command> [role or user]` (one rule, or all of the command's), and `show` (the guild's rules as an embed). Command choices are the commands and groups in ADR 0002. Uses `store.AddRule`/`RemoveRules`/`Rules`; replies green on change (SPEC §8, §11). The denial reply in `perms.go` already points at `/settings permissions` (kept in 3.11a); confirm it matches. Done: replies are ephemeral (admin housekeeping); a mentionable target is a role when Discord resolves it as one.
- [x] **3.11c** Review follow-ups for 3.11b: `internal/bot/perms.go` `showRules` puts every rule in one embed description (4096-char cap, ~175 rules), so a long list makes Discord reject the reply; truncate with "…and N more"; `internal/bot/perms.go` `editRules`/`showRules` dereference `p.rules` without the nil guard `gate` has (`play.go:78` says nil allows every command), guard with a note or drop that comment; `editRules` "Allow takes a role" branch is unreachable from Discord (Role option), delete it.
- [x] **3.12** Fetch direct stream URLs in Go and pipe them into ffmpeg, instead of letting ffmpeg open the URL. Real use (2026-11-08): after a reboot the owner's PC had IPv6 addresses but no working IPv6 route, and playback went from instant to a 10–20 s start with 2–10 s dropouts. No code or tool had changed. Measured on that PC: IPv6 connects to YouTube time out (10 s) while IPv4 takes 50 ms; Go's dialer falls back to IPv4 in ~300 ms, but ffmpeg (4.0.2 from PATH) fetched 60 s of audio in 7.5 s, which Go fetches in 0.2 s. A direct URL fetched with no `Range` header is throttled to ~32 KB/s (~2× real time), and any `Range` header, even `bytes=0-`, gets 5–15 MB/s. In `internal/audio` (`stream.go`), read `AudioRef.Stream` with net/http using `Range` requests, write the bytes into ffmpeg's stdin (`-i pipe:0`, as the yt-dlp path already does), and drop ffmpeg's `-reconnect`/`-rw_timeout` flags. A dropped or stalled connection resumes from the byte offset it reached, with a new `Range` request (bounded retries on the Clock, then the stream errors and the worker's existing retry/skip runs). Handle a server that ignores `Range` (200 instead of 206). A failure before the Ogg header still falls back to yt-dlp. Bytes stay in memory, never on disk (SPEC §5 "Streams, not files"). The URL stays redacted from errors and logs. Tests run against an `httptest` server (drop mid-body → resumes at the right offset; 200 ignoring Range; 403 before the header → yt-dlp fallback) with the existing ffmpeg stub. Update SPEC §7.4 steps 2–3 (step 3 credits "ffmpeg's reconnect") and add a note to ADR 0001. Propose the plan first (stream pipeline).
- [x] **3.13** Make yt-dlp skip a broken IPv6 route. Same PC: yt-dlp took over 100 s on one lookup ("Downloading webpage") and 4 s with `--force-ipv4`. yt-dlp runs on every fallback (native client timeout, catalog-miss videos, the stream retry), so a broken route turns each fallback into minutes. In `internal/audio`, add a reachability check that dials `www.youtube.com:443` over tcp6 and tcp4 with a short deadline on the Clock, once at startup (before the bot connects, bounded to ~2 s) and then every 10 min, in a goroutine owned by `run`'s context (wired in `cmd/orpheus/main.go` like `UpdateLoop`). When tcp6 fails and tcp4 works, add `--force-ipv4` to every yt-dlp run (`YtDlp` search/resolve and the `Streamer` fallback). Otherwise add nothing, so IPv6-only hosts keep working. Log one plain Info line when the mode changes ("IPv6 isn't reaching YouTube on this machine; using IPv4"). The user never has to change anything. The dialer is injected so tests fake both outcomes without network. Note it in SPEC §9 Resilience.
- [x] **3.13b** Review follow-ups for 3.13: `internal/audio/route.go:44` a host with no IPv6 stack logs "IPv6 isn't reaching YouTube" and forces IPv4 (harmless; maybe word the line for that case); `internal/audio/route.go:26,55` `Check` and `Loop` repeat the nil-Clock default.
- [ ] **3.14** Log audible gaps, then check the fix in real use. Add one Warn line per gap where playback went silent mid-track (pauses, skips, and track ends excluded), with guild, gap length, position in the track, and which side ran dry: the source (no packet from ffmpeg in time) or voice (packets waiting but not taken). Decide in plan mode where to measure it (worker packet arrival vs the voice provider; plan mode, worker concurrency). Done when the owner, on the same PC with IPv6 still broken, plays several songs with friends: audio is heard within ~1 s of the search finishing, no dropouts are heard over a full song, and no gap lines appear. If a gap shows at track start with no source cause, check the DAVE item in Parked.
- [ ] **3.14b** Review follow-ups for 3.14: `internal/player/gap_test.go:60` loop variable `w` shadows the `*Worker` `w`; rename it (e.g. `sub`).
- [ ] **3.15** Log every button and menu interaction (now-playing controls, choice menus, "Not this one?", queue and history pages) at Info, with guild, user ID, custom ID, and outcome (done, refused and why, stale). Also log at Info every time the bot leaves voice, with the reason (stop, idle, alone, disconnected, error). Real use: the bot left mid-song saying "someone disconnected me", nothing showed in the server audit log, and nothing in Orpheus's logs showed whether a button was pressed. Log user IDs only, never message content (SPEC §9 Secrets).
- [ ] **3.16** Tell a voice-server failure apart from a real disconnect (promoted from Parked, from 2.11). `internal/bot/voice.go` `OnVoiceStateUpdate` reports any bot leave as `player.ErrDisconnected`, including disgo giving up after a fatal voice gateway close (e.g. 4006). That is the likely cause of the real-use leave in 3.15. Wrap disgo's `GatewayCreateFunc` to see the close code: treat only 4014 (kicked or channel deleted) as a disconnect, and reconnect on the rest through the worker's existing reconnect path. Log the close code. Test with the fake voice. Plan mode (worker concurrency).
- [ ] **3.17** Log enough when an error drops or reconnects voice to work out what happened afterwards, in both dev (`ORPHEUS_LOG_LEVEL=debug`) and production (the default `info`). At the point of the drop or reconnect (after 3.16), log one Warn line with guild, voice channel, the close code or error chain, what was playing and how far in, time since joining, and time since the last packet sent. At Debug, also log the voice gateway's state changes (connect, resume, close) so a dev run shows what led up to it. Today logs go only to stdout (`cmd/orpheus/main.go:75`), so an exe user loses them when the console window closes. Decide in plan mode whether to also write a size-capped log file next to `orpheus.env` (SPEC §9; an ADR if it changes where Orpheus writes). The token never appears in any of it (SPEC §9 Secrets).
- [ ] **3.18** Make sure every command, button, and menu that changes playback or the queue requires the caller to be in the bot's voice channel. `controlCheck`/`allowed` and `voiceCheck`/`inVoice` already cover `/play`, `/pause`, `/resume`, `/skip`, `/stop`, the queue edits, the now-playing buttons, the choice menus, "Not this one?", and history picks. Look for gaps (any new handler, plus `/queue show` and history pages staying open as read-only), use one shared check for both, and add a table test that walks every playback- or queue-changing handler with a caller outside the channel (SPEC §8 Commands, §11).

**Exit criteria:**
- Every point in `docs/USAGE-FEEDBACK.md` is fixed or shipped, or the owner has agreed to park it.
- `/play` to first audio and the gap between tracks meet the targets set in 3.1 and 3.2.
- The golden set, including the new misses, passes at or above its baseline.
- The owner has used it in their server again and is satisfied.

---

## Stage 4 — Packaging

**Goal:** easy for someone who isn't the author to install and run.

- [ ] **4.1** Add versioning: the version is injected by `-ldflags` and shown by `orpheus version` and at startup. Add a local release script that builds all targets, archives them, writes SHA-256 checksums, and creates a GitHub release with `gh` (SPEC §9 Portability).
- [ ] **4.2** Add Developer Portal screenshots to the README walkthrough, plus a troubleshooting section (token rejected, bot can't join or speak, YouTube errors).
- [ ] **4.3** Build and push the Docker image locally to GHCR (multi-arch amd64/arm64 via buildx), and update the compose example to use it.
- [ ] **4.4** Run a fresh-machine test on Windows, a headless Linux box, and macOS following only the README, and fix every snag found.

**Exit criteria:** a fresh machine goes from download to music playing in a Discord server in under 10 minutes following only the README, on Windows, Linux, and via Docker.

---

## Later / future (not planned yet)

- Optional prefix commands (default off, configurable prefix) mapped to the same command logic (SPEC §8 [L]).
- Spotify track links resolved via title and artist (SPEC §8 [L]).
- YouTube/SoundCloud playlist URLs (SPEC §8 [L]).
- `/queue clear`, `/shuffle`, `/loop` (SPEC §8 [L]). (`/queue remove` is 3.10.)
- Optional CI running tests on PRs, never required for releases (SPEC §8 [L]).
- Sharding for public-scale hosting (SPEC §4).

---

## Working agreements

- **One stage at a time.** Finish the exit criteria before starting the next stage.
- **One task per session, one task per commit.**
- **Keep docs true.** If implementation changes a decision, update SPEC.md/PLAN.md or add an ADR in the same change.
- **Definition of done:** code, tests, docs updated if needed, reviewer run, task ticked.

---

## Parked

Ideas and tangents captured mid-work (via `/devflow:park`). Not scheduled. Review them at the start of each stage.

- **Split `/queue` permissions into view and change** (from 3.11): one rule target covers show/move/swap/remove, so an admin can't let everyone view the queue while limiting who reorders it. Add a `queue-edit` target (or per-subcommand targets) in `internal/bot/perms.go` if asked for.
- **Open the next stream near the current track's end** (from 3.2a): `prepare` opens it as soon as a track starts, and it idles until the switch. If `stream failed, retrying` shows up on the first packets of a queued track in real use, open it only in the last ~30 s of the current one (a Clock timer in the worker).
- **Stop YouTube Music song search at the first match** (from 2.13b): `FindAudio` checks only the top "Songs" result (`songsLimit = 1`) because yt-dlp fully extracts each one (~2 s apiece). If wrong-version top results show up in real use, change `AudioSearch` (SPEC §10.3) to stream yt-dlp's per-result output and stop at the first match, then raise the limit.
- **Deezer errors are dropped silently** (from 1.4): `Searcher.Search` falls back to YouTube without logging why (`shortcut:` in `internal/search/pipeline.go`). Search is wired into the bot since 2.13; give `Searcher` a logger and log the cause.
- **No built-in Last.fm key yet** (from 2.2): `builtinKey` in `internal/search/lastfm/client.go` is empty (`shortcut:`), so without `ORPHEUS_LASTFM_KEY` search is Deezer-only. Set it once a maintainer key exists and its terms are checked (SPEC §14 open question).
- **The URL local-network guard can be bypassed** (from 2.13): `checkPublic` in `internal/search/lan.go` (`shortcut:`) checks the host's addresses once, but yt-dlp re-resolves DNS and follows redirects, so DNS rebinding or a redirect to a LAN address gets through. Accepted for a self-hosted bot; if Orpheus ever serves untrusted guilds, route yt-dlp through a filtering proxy.
- **Search cache drops everything when full** (from 2.6 review): `ttlCache.put` in `internal/search/cache.go` clears all entries at `cacheMax` when none have expired (no LRU). Upgrade to LRU if a busy bot hits Deezer rate limits.
- **Some originals are missing from Deezer entirely** (from 2.7): Adele's "Someone Like You" is in neither Deezer's search nor her top 100, so "somone like you adele" shows choices. If more such misses show up in real use, also search the likely artist's albums, or use Last.fm `track.search` matches as candidates.
- **Daft Punk's "Alive 2007" isn't seen as live** (from 2.7): the album pun has no "live" word. Leave it unless real use shows more album-name variants.
- **Two "Not this one?" swaps at once: the later one wins silently** (from 2.15): `plays.swap` reads the entry, finds audio (seconds), then calls `Worker.Replace`, so a swap made in between is overwritten. Rare at self-hosted load. If it shows up, have `Replace` take the track the caller saw and return `ErrStale` when it changed.
- **The play reply may keep showing the old song after a swap** (from 2.15): `onSwap` edits the reply with `rest.UpdateMessage`, which needs the bot to see the channel (slash commands work without that); a failure is only logged. Since 2.16 the now-playing message (same permission) shows the swapped song via `EventStarted`, so only the play reply can lag. Leave it unless users report it.
- **No live progress in the now-playing message** (from 2.16): `npMessage` in `internal/bot/nowplaying.go` (`shortcut:`) shows the length, and the position only while paused, because the message is edited only on player events. If users want a progress bar, edit it on a Clock timer (mind Discord rate limits).
- **A stop followed quickly by /play never shows "Stopped"** (from 2.16): `nowPlaying.flush` shows only the latest event, so an `EventLeft` superseded before it's shown reuses the old message for the new song. Fine for one message per guild; revisit if left reasons go missing in practice.
- **`TestWorkerTimeouts` alone cases flake about 1–3 in 100 runs** (seen in 2.16, also before its changes): the `EventLeft` never arrives after advancing past the alone deadline. Likely a wake/timer ordering race between `arm`, `clock.Fake.Advance`, and the buffered `wake` channel. Investigate before it bites CI.
- **Ctrl+C at the wizard's token prompt may leave the terminal not echoing on Linux/macOS** (from 2.19): `term.ReadPassword` turns echo off, and default SIGINT handling exits without restoring it (`stty sane` fixes it). If users hit it, catch SIGINT around the masked read and restore with `term.Restore`.
- **yt-dlp single-file builds start slowly** (from 3.1 planning): the PyInstaller one-file exe takes ~1.3 s just to start on Windows. If yt-dlp stays on the hot path after 3.1b, try the folder (zip) builds from `setup.Installer`'s `assetFor`, still checksum-verified.
- **README clone URL is a placeholder** (from 2.21b): `README.md` says `git clone https://github.com/<owner>/orpheus` because the repo has no public remote yet. Set the real URL when the repo is published (4.1).
- **Picked YouTube videos still pay yt-dlp extraction** (from 3.1c): catalog-miss choices (videos picked from the menu) have no `AudioRef.Stream`, so they play through yt-dlp (~4 s to first audio). Call `StreamURL` for a picked video in `plays.pick`'s path through `search` when it matters.
- **Autocomplete makes up to ~7 Deezer calls per keystroke** (from 3.6): ranked `Suggest` runs the artist top-track expansion (up to 3 artists, 2 calls each) on every autocomplete request; Deezer allows ~50 requests per 5 s per IP. Caches soften it. Measure on real use; if bursts hit the limit, skip the expansion for short prefixes or debounce per user.
- **yt-dlp from PATH is never updated** (from 3.13 planning): `Installer.Ensure` prefers PATH, and `UpdateLoop` only updates the copy in `ToolsDir`, so a winget/pip yt-dlp stays at whatever version the user installed (the owner's was 2026.10.26). YouTube breaks old yt-dlp often. Prefer a managed copy in `ToolsDir`, or update the PATH one when it's ours to update.
- **Very old ffmpeg on PATH is used as-is** (from 3.12 planning): the owner's PATH ffmpeg is 4.0.2 (2018, Chocolatey). After 3.12 ffmpeg no longer touches the network, so it matters less. If it causes trouble, check the version at startup and use the downloaded BtbN build when PATH's is too old.
- **The first frames after joining may be unplayable under DAVE** (from 3.12 planning): until dave-go's first epoch is ready, `Encrypt` sends frames unencrypted (passthrough), which E2EE clients may drop, so the start of a track right after a join could be lost. dave-go exposes `ShouldHoldFrames`/`WaitReady` via `session.WithSessionHook`. Check with debug logs (`dave_session` lines vs "play timing") in 3.14's real-use run before changing anything.
