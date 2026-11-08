# Architecture Decision Records

One file per significant decision: `NNNN-short-title.md`, numbered in order. Copy `0000-template.md`.

Write an ADR when a choice is hard to reverse, adds a significant dependency, or changes something
the SPEC states. If the decision changes the SPEC, update `docs/SPEC.md` in the same commit.

ADRs are never deleted. A reversed decision gets a new ADR that supersedes the old one, and the
old one's status is changed to `Superseded by NNNN`.

| # | Title | Status |
|---|---|---|
| 0003 | [Write logs to a capped file in the data dir](0003-log-file.md) | Accepted |
