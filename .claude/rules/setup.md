---
paths:
  - "internal/setup/**"
  - "internal/config/**"
---

# Setup and config rules

- Downloads are verified against published checksums before being marked executable or used. A mismatch deletes the file and fails with a clear message (SPEC §9 Supply chain).
- ffmpeg and Deno on PATH are preferred over downloads; yt-dlp is always the managed copy, with PATH only as a fallback when the download fails. Downloads go to the tools dir (default `data/tools/`), never next to the source tree (SPEC §7.5 step 3).
- The token is read with masked input, never echoed, logged, or included in errors. `orpheus.env` is written owner-only (SPEC §7.6, §9 Secrets).
- Env vars override `orpheus.env`. Every setting except the token has a working default (SPEC §5, §7.5 step 1).
- Wizard text assumes no Discord developer knowledge: one step at a time, saying exactly what to click (SPEC §7.6).
- No TTY and no token means exit pointing to the self-hosting guide (docs/SELF-HOSTING.md). Never block waiting for input in Docker (SPEC §7.5 step 2).
