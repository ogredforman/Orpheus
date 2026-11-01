@AGENTS.md

## Claude Code

- Use plan mode for any task that touches the domain types (SPEC §6), the interfaces in SPEC §10.3, the guild worker's concurrency (`internal/player`), or search scoring (`internal/search`).
- Orient with `docs/CODEMAP.md` before reading code.
- Workflows (devflow plugin): `/devflow:next-task` (do the next PLAN task), `/devflow:park <idea>`
  (capture an idea without doing it), `/devflow:progress` (where things stand).
- The `devflow:reviewer` subagent checks diffs against the hard rules above. Use it before finishing any task.
- Hooks (`tools/hooks`, wired in `.claude/settings.json`):
  - gofmt runs after every edit.
  - Edits to committed migrations in `internal/store/migrations/` are denied.
  - You're asked before `go get` and other dependency installs, and anything setting `CGO_ENABLED=1` is denied.
  - `go build` and `go vet` must pass when a turn ends.

  If a hook blocks you, fix the cause; don't work around it.
