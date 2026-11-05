# InnerTube fixtures

Recorded by `go test ./internal/youtube -run Record -record` (live InnerTube) and served by the
`fixtureServer` in `internal/youtube/fixture_test.go`.

- `songs/<key>.json`, `videos/<key>.json`: search result rows only (`musicResponsiveListItemRenderer`,
  `videoRenderer`), pruned to the keys the parser reads. `<key>` is `search.FixtureKey(query)`.
- `player/<videoId>.json`: `/player` (VISIONOS), pruned; stream URLs are replaced with
  `https://redacted.invalid/videoplayback?itag=N` because live ones contain the caller's IP.

Hand-written (not touched by `-record`):

- `visitor.json`: `visitor_id` response with a fake id.
- `player/LOGINREQ001.json`: refused (`LOGIN_REQUIRED`).
- `player/CIPHERONL01.json`: audio only behind `signatureCipher`.
- `player/AACONLY0001.json`: no Opus, only AAC (itag 140) audio; uploader is a " - Topic" channel.
