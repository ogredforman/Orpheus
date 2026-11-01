---
paths:
  - "internal/player/**"
  - "internal/audio/**"
---

# Player and audio rules

- The guild worker is the only goroutine that reads or writes its `GuildPlayer`. Commands and replies travel over channels; no mutexes guarding player state from outside (SPEC §7.4 step 1).
- Each worker recovers panics at its top level, logs them with the guild id, and tears down cleanly (leave voice, stop child processes) (SPEC §7.4 step 6).
- Every yt-dlp/ffmpeg child process is tied to a context and killed on Close, cancel, skip, and stop. Tests assert no leaked processes or goroutines (SPEC §7.4, §9 Resilience).
- Opus packets are sent at 20 ms frames from the Ogg stream as-is. No decoding or re-encoding in Go (SPEC §10.1).
- Timeouts and retries use the injected `Clock`, so tests advance time deterministically (SPEC §10.4).
- A failing track is retried once with a freshly resolved URL, then skipped with a user-visible reason. Never hang on a dead stream (SPEC §7.4 step 4).
