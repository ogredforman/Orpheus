---
paths:
  - "internal/bot/**"
---

# Discord adapter rules

- Handlers are thin: parse the interaction, call `search`/`player`, render the reply. No search or playback logic here (SPEC §10.4 "Discord gateway").
- Every interaction is answered or deferred within 3 s. Autocomplete returns within 2.5 s or returns empty (SPEC §7.2, §9 Latency, §11).
- Errors that concern only the caller are ephemeral. Component clicks on stale messages get an ephemeral explanation, never silence (SPEC §11).
- Command logic must not depend on how a command arrived, so prefix commands can reuse it later (SPEC §4).
- Custom IDs on components encode what's needed to act (guild, entry id, page) and are validated on receipt; never trust them blindly.
