# Code map

A short orientation to the code, so a task can start without reading whole packages. Read this
first, then open only the files you'll change or call. Keep it current: when a task adds a
package, a public entry point, or a test fixture, update the matching line here in the same commit.
Signatures here are summaries; `go doc ./internal/<pkg>` gives the exact ones.

## Reading the docs cheaply

- SPEC sections by heading: `awk '/^### 7.1/,/^### 7.2/' docs/SPEC.md` (or `/^## 7\./,/^## 8\./` for a whole section).
  Worth knowing: §5 principles, §6.1 entities, §7.1 search flow, §7.4 guild worker, §10.2 layout, §10.3 interfaces, §10.4 fakes, §13 tuning values.
- PLAN: `grep -n '\[ \]' docs/PLAN.md | head` for the next tasks; read only the current stage's section.
- ADRs: none yet (`docs/adr/0000-template.md` is the template).

## Wiring

`cmd/orpheus/main.go`: `config.Load("orpheus.env")` → slog logger at `cfg.LogLevel` → `run(logger)`, which waits for SIGINT/SIGTERM.
`orpheus search [-fake] [-fixtures dir] <query>` is dispatched before `config.Load` (needs no token) to `runSearch` in `search.go`: by default `realSearcher` loads `orpheus.env` (no token needed), runs `setup.Installer.Ensure` on `ToolsDir`, and wires `deezer.Client`, `lastfm.Client`, and `audio.YtDlp`; `-fake` uses the fixture fakes instead. No caches (one-shot).
Nothing else is wired yet; dependencies get constructed here as they are implemented.

## Packages / modules

- **cmd/orpheus**: entry point. `main`, `run`; `runSearch(ctx, args, w)`, `realSearcher(ctx)`, `searchAndPrint`, `printResult` (the `search` subcommand, tested in `search_test.go` on the Daft Punk fixture).
- **cmd/voicespike**: temporary disgo + dave-go playback spike (PLAN 0.2); deleted once `internal/bot` has real voice.
- **internal/config**: env + `orpheus.env` loading, env wins. `Load(path) (Config, error)`, `Config`, `Secret` (redacts the token in logs/fmt).
- **internal/clock**: `Clock{Now, AfterFunc}`, `Timer{Stop}`, `Real()`. The only place allowed to call `time.Now`/`time.AfterFunc`. `NewFake(start)` → `*Fake` with `Advance(d)`.
- **internal/search**: entities `CatalogTrack`, `Candidate`, `SearchResult`, `AudioRef`, `Track`; interfaces `Catalog` (Deezer: `Search`, `Track`, `ArtistTop`), `Popularity` (Last.fm: `Listeners`, `TrackArtists`), `AudioSearch` (yt-dlp). `FixtureKey(s)` names fixture files. `Normalize(s) Query{Raw, Tokens, Variants}` (fold, strip punctuation, tokenize) and `DetectVariants(tokens)`; the variant word list is `variantWords` (aliases in `variantAliases`) in `normalize.go`. Scoring (`score.go`, unexported): `defaultWeights()` holds every weight/threshold/margin; `scoreCandidate(q, track, listeners, top, w) Candidate` (listeners relative to `top`), `decide(cands, w) SearchResult`, `splitTitle` (song name vs version qualifier), `songKey`. Pipeline (`pipeline.go`): `Searcher{Catalog, Popularity, Audio, Clock}`; `Search(ctx, input) (*Track, SearchResult, error)` (URL path, `candidates` = Deezer search + likely artists' top tracks (`likelyArtists`, `songInQuery`, `songName`), Last.fm with timeout, audio retry, catalog-miss fallback; nil Track = show choices); `SameArtist(a, b)` (name match ignoring case, accents, leading "the"); `FindAudio(ctx, CatalogTrack)` (step 8, for picked tracks); `ErrNoAudio`, `ErrBadURL`; limits/timeout consts at its top.
- **internal/search** caches (`cache.go`): `CachedCatalog{Catalog, Clock, TTL}`, `CachedPopularity{Popularity, Clock, TTL}` wrap every interface method with an in-memory TTL cache (`DefaultCacheTTL` 24 h when TTL is 0, `cacheMax` entries, errors not cached). Not wired yet; the bot's long-lived Searcher uses them.
- **internal/search/deezer**: `Client{HTTP, BaseURL}` (real Catalog on api.deezer.com; zero value works; Deezer error code 800 and bad ids → `ErrNotFound`; `ArtistTop` = `/search/artist` exact name with most fans → `/artist/{id}/top`), `Fake{Dir, Err}` (Catalog over fixtures), `ErrNotFound`.
- **internal/search/lastfm**: `Client{HTTP, BaseURL, Key}` (real Popularity on Last.fm track.getInfo and track.search, via `call`; an autocorrected answer for another artist → 0; empty Key → `builtinKey`, currently empty so it returns 0 without a request; error 6 → 0 listeners; errors never contain the key), `Fake{Dir, Err}` (Popularity over fixtures).
- **internal/audio**: `YtDlp{Path, Deno}` (`ytdlp.go`, real AudioSearch: args in `songsArgs`/`videosArgs`/`resolveArgs`, output trimmed by `infoTemplate`, parsed by `decodeInfos`), `FakeSearch{Dir, Err}` (AudioSearch over yt-dlp fixtures), `ErrNotFound`. `Streamer{YtDlp, Deno, FFmpeg}` (`stream.go`, real player.Streamer: yt-dlp → ffmpeg `ffmpegArgs()` with `loudnorm` → `oggSource` over pion oggreader; `NextPacket` returns the pipeline's error instead of EOF when a process failed; Close/cancel kill both).
- **internal/player**: `QueueEntry` (with worker-assigned `ID`), unexported `guildPlayer` (worker-owned state); interfaces `Streamer`, `OpusSource`, `Voice`, `VoiceConn`, `Store` (`player.go`). `Start(ctx, guildID, Deps) *Worker` (`worker.go`): one goroutine per guild running closures sent by `Enqueue` (joins voice on first use; pos 0 = playing now), `Replace` (by id, `ErrStale`), `Move`, `Swap` (1-based, `ErrPosition`); a `pump` goroutine per stream calls `Streamer.Open` and reads packets under a Clock watchdog (`openTimeout` 30 s, `stallTimeout` 15 s → `errStalled`; `joinTimeout` 15 s for Join); EOF → history + next, error → one retry resuming at the packet it broke on → `EventSkipped` + next. `Deps{Streamer, Voice, Store, Clock, Log, OnEvent}`, `Event{Kind: EventStarted|EventSkipped}`. Pure queue ops in `queue.go`. Imports search, store, clock.
- **internal/store**: `HistoryEntry`, `GuildSettings`; `Open(ctx, path) (*DB, error)` (modernc SQLite, one connection, applies `migrations/NNNN_*.sql` above `PRAGMA user_version`), `DB` implements `player.Store` (`AddHistory` trims to `historyMax` 500 per guild; `History` newest first; unset settings = zero durations), `Close`. Not wired yet. Tests use a `t.TempDir()` database.
- **internal/setup**: interfaces `TokenValidator`, `ToolInstaller`; `Tools{YtDlp, FFmpeg, Deno}` paths. `Installer{Dir, HTTP, BaseURL, Clock, Log, LookPath, GOOS, GOARCH}` (`install.go`, real ToolInstaller): `Ensure(ctx)` (PATH → Dir → checksum-verified GitHub download; per-platform assets in `assetFor`), `UpdateLoop(ctx)` (yt-dlp check now + every `UpdateInterval`, `RetryInterval` after failure). Tests: `releaseServer` fake GitHub in `install_test.go`.

## Tests and fixtures

- `ORPHEUS_LASTFM_KEY=<key> go test ./internal/search -run Golden -record`: before scoring, fetches each golden query from live Deezer (`recordDeezer`), then runs `Rank` over `deezerRecorder`/`lastfmRecorder` so exactly the artist top tracks and Last.fm lookups the pipeline makes are recorded; `writeFixture` trims responses to `fixtureShape`. The only live-call path.
- `go test ./internal/audio -run Recorded -record`: runs the real yt-dlp (PATH) and rewrites the Queen fixtures under `ytdlp/`; without the flag `TestRecorded` checks parsing on them.
- Golden set: `testdata/search/golden.json` (`baseline` + `queries[{query, artist, title, kind}]`); `TestGolden` in `internal/search/golden_test.go` grades `Searcher.Rank` (catalog decision only, from `export_test.go`) with `sameSong` (same artist and song name, non-variant qualifier allowed), logs misses with their top 3 scores, skips queries without a Deezer fixture, fails below `baseline`.
- Search fixtures: `testdata/search/fixtures/` (format and hand-written list in its `README.md`). Fake `Dir` is that root; from a package: `../../testdata/search/fixtures` (or `../../../` under `internal/search/*`).
- Audio fixture: `testdata/audio/tone.ogg` (1 s sine, Opus/Ogg made with `ffmpegArgs`' settings). `internal/audio/run_test.go` `TestMain` makes the test binary act as yt-dlp/ffmpeg via `ORPHEUS_YTDLP_STUB`.
- Fakes: `clock.Fake`, `deezer.Fake`, `lastfm.Fake`, `audio.FakeSearch` (exported); `fakeStreamer` (`failSources`, `gate`)/`fakeVoice`/`fakeConn` in `internal/player/fake_test.go`, `fakeStore` + `start` harness in `worker_test.go`; `fakeValidator`/`fakeInstaller` in `internal/setup/fake_test.go`.
- Search pipeline tests that use the fakes must be `package search_test` (the fake packages import `search`).
- Pipeline tests (`internal/search/pipeline_test.go`) write per-case fixtures to `t.TempDir()` with `writeFixtures` + `deezerFile`/`songsFile`/`videosFile`.
- One package quickly: `go test ./internal/<pkg>/ 2>&1 | tail -30`.
