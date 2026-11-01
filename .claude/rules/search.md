---
paths:
  - "internal/search/**"
  - "testdata/search/**"
---

# Search rules

- All score weights, the confidence threshold, and the runner-up margin live in one place (one struct or const block). No magic numbers in scoring code (SPEC §7.1 step 6).
- Any change to normalization, scoring, or the pipeline runs `go test ./internal/search -run Golden` and reports first-pick accuracy before/after in the task summary (SPEC §12).
- The stored golden baseline may only go up. Never edit `golden.json` expectations to make a test pass; a wrong expectation is changed only with the owner's approval (SPEC §12).
- A search miss found in real use gets a golden entry and fixture before the fix (SPEC §12).
- Recorded fixtures are refreshed only with `-record`, never hand-edited to change behavior. Hand-written fixtures from task 1.1 are marked as such (SPEC §10.4).
- Popularity lookups are concurrent, bounded by a timeout, and optional: an error or timeout scores as 0 listeners, never as a failure (SPEC §7.1 step 5, §5).
