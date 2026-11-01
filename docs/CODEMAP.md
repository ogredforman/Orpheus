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
Nothing else is wired yet; dependencies get constructed here as they are implemented.

## Packages / modules

- **cmd/orpheus**: entry point. `main`, `run`.
- **cmd/voicespike**: temporary disgo + dave-go playback spike (PLAN 0.2); deleted once `internal/bot` has real voice.
- **internal/config**: env + `orpheus.env` loading, env wins. `Load(path) (Config, error)`, `Config`, `Secret` (redacts the token in logs/fmt).
- **internal/clock**: `Clock{Now, AfterFunc}`, `Timer{Stop}`, `Real()`. The only place allowed to call `time.Now`/`time.AfterFunc`.
- **internal/search**: entities `CatalogTrack`, `Candidate`, `SearchResult`, `AudioRef`, `Track`; interfaces `Catalog` (Deezer), `Popularity` (Last.fm), `AudioSearch` (yt-dlp). Declarations only.
- **internal/player**: `QueueEntry`, unexported `guildPlayer` (worker-owned state); interfaces `Streamer`, `OpusSource`, `Voice`, `VoiceConn`, `Store`. Declarations only. Imports search, store, clock.
- **internal/store**: `HistoryEntry`, `GuildSettings`. Implements `player.Store` (later).
- **internal/setup**: interfaces `TokenValidator`, `ToolInstaller`; `Tools{YtDlp, FFmpeg, Deno}` paths.

## Tests and fixtures

- No shared fakes or fixtures yet (PLAN 1.1 adds the fakes, with fixture files under `testdata/search/fixtures/`).
- One package quickly: `go test ./internal/<pkg>/ 2>&1 | tail -30`.
