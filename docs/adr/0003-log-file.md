# 0003. Write logs to a capped file in the data dir

- **Status:** Accepted
- **Date:** 2026-11-08
- **PLAN task:** 3.17

## Context

Logs went only to stdout. An exe user who double-clicks Orpheus loses them when the console
window closes, so a voice drop can't be worked out afterwards (PLAN 3.17). Orpheus already
writes to the data dir (database, tools), and in Docker that is the only writable place (`/data`).
At Debug, disgo logs raw gateway payloads, which hold the bot token and voice secrets (SPEC §9 Secrets).

## Options considered

1. **Stdout only:** nothing new to write. Exe users keep losing their logs.
2. **File next to `orpheus.env`:** that's the working dir, which isn't writable in the Docker image.
3. **File in the data dir, size-capped:** works for the exe (`data/` next to `orpheus.env`) and Docker alike.

## Decision

Every log line also goes to `<data dir>/orpheus.log`, written owner-only (0600). At 5 MB it
moves to `orpheus.log.1` (replacing the old one), so the two never hold much more than 10 MB.
Every attribute passes `config.Redact` first, which removes the bot token and the gateway
payloads' `token`/`secret_key` fields at any level. If the file can't be opened, Orpheus logs to
stdout alone and says so.

## Consequences

The data dir now holds personal-ish data beyond the database (user and guild IDs, track titles),
already covered by `/data/` being git- and docker-ignored. A new secret in a log must be covered by `Redact`.
