# Orpheus

Orpheus is an open-source (AGPL-3.0), self-hostable Discord music bot whose core feature is search that finds the song you meant. It resolves the canonical recording from a music catalog (Deezer, with Last.fm listener counts for popularity), penalizes live/remix/cover variants the query didn't ask for, then finds that recording's audio on YouTube Music. Stack: Go with `CGO_ENABLED=0`, disgo + dave-go for Discord and voice, yt-dlp + Deno + ffmpeg for audio (streamed, never stored), and SQLite via `modernc.org/sqlite`. It ships as one binary per platform plus a Docker image, and needs only a bot token.

- Product and architecture: `docs/SPEC.md` (source of truth for *what* and *why*)
- Build order and task list: `docs/PLAN.md` (source of truth for *what to do now*)
- Decisions: `docs/adr/`
- Where the code lives, key signatures, test fixtures: `docs/CODEMAP.md` (from Stage 0 onward)

## Before any task

- Read the task in `docs/PLAN.md` and only the SPEC sections it touches. Don't read the whole SPEC by default.
- Orient with `docs/CODEMAP.md`, then read only the functions and files you'll change or call
  (signatures, `grep -n`, line ranges), not whole packages. Everything read stays in context for every later turn.
- The current stage is the one named at the top of `docs/PLAN.md`. Do not implement anything tagged
  for a later stage. Add it to the "Parked" section of PLAN.md instead.
- If a task is ambiguous or conflicts with the SPEC, stop and ask. Don't guess on data model or API shape.
- For anything touching more than 2 files, propose a plan and wait for approval before writing code.

## Commands

These are created in Stage 0 task 0.1. Until then, they don't exist.

- `go test ./...`: all tests. Must pass before a task is finished.
- `go vet ./...`: lint (static checks). Must pass, and `gofmt -l .` must print nothing.
- `go build ./...`: build all packages.
- `scripts/build.ps1` / `scripts/build.sh`: release build of all six platform binaries with `CGO_ENABLED=0` (stub until task 2.20).

## Hard rules

- The build is pure Go: `CGO_ENABLED=0` for every target, and no dependency that requires cgo. Adding one needs a SPEC change first (SPEC §5 "Local builds, no cgo", §9 Portability).
- Every external dependency goes through its interface from SPEC §10.3: `Catalog` (Deezer), `Popularity` (Last.fm), `AudioSearch` and `Streamer` (yt-dlp/ffmpeg), `Voice` (Discord voice), `TokenValidator`, `ToolInstaller`. Packages outside the implementing one never call those services directly (SPEC §10.3).
- Tests use the fakes from SPEC §10.4 and never call a real external service. Live calls happen only behind the explicit `-record` flag (SPEC §10.4, §12).
- Code that depends on time (timeouts, caches, update schedules) uses `internal/clock.Clock`, never `time.Now`/`time.AfterFunc` directly (SPEC §10.3, §10.4).
- A guild's `GuildPlayer` state is mutated only by that guild's worker goroutine. Other code sends it commands over its channel. No shared mutable state across guilds (SPEC §7.4, §4).
- Only `internal/bot` (including the real `Voice` adapter) and the temporary `cmd/voicespike` import disgo. `search`, `player`, `audio`, and `store` know nothing about Discord types beyond IDs (SPEC §4, §10.2).
- Audio is streamed and never written to disk (SPEC §5 "Streams, not files").
- A panic or error in one guild's worker never exits the process or affects another guild, and no user input can crash the process (SPEC §5 "Failures stay contained", §9 Resilience).
- The bot token never appears in logs, error messages, or test output. `orpheus.env` is written owner-only where the OS supports it (SPEC §9 Secrets).
- Downloaded tool binaries are checksum-verified before use (SPEC §9 Supply chain).
- Last.fm (and any optional service) failing never fails a search or command (SPEC §5 "Optional services stay optional").
- Search never auto-picks a variant (live, remix, cover, etc.) unless the query contains that word. The golden-test baseline is never lowered (SPEC §5 "Studio recording by default", §12).
- No web UI or HTTP server (SPEC §5 "Discord-native interaction").
- Product principles in SPEC §5 are requirements, not style.
- New dependencies need a one-line reason in the commit message. Significant ones get an ADR.

## Style

- Go idioms per `.claude/rules/go.md`. Area rules live in `.claude/rules/<area>.md`.
- Tests sit next to the code, table-driven where it fits. Fixtures live in `testdata/` (SPEC §12).
- User-facing text (Discord replies, wizard steps) is plain language that assumes no Discord developer knowledge (SPEC §7.6, §11).
- A deliberate shortcut with a known limit gets a `shortcut: <limit>, <when to upgrade>` comment
  and a matching entry in PLAN.md's `## Parked` section.

## Finishing a task

1. Tests added or updated; the test and lint commands pass.
2. Run the `devflow:reviewer` agent on the diff and fix any Blocking findings.
3. Tick the task `[x]` in `docs/PLAN.md`.
4. If a design decision changed, update `docs/SPEC.md` or add `docs/adr/NNNN-title.md` in the same commit.
   If a package, public entry point, or test fixture was added or moved, update `docs/CODEMAP.md`.
5. One task per commit. Message format: `<area>: <what changed> (PLAN <stage>.<task>)`.
   `/devflow:next-task` commits after review; to commit by hand instead, add the line `- Auto-commit: off` here.
