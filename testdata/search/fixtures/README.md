# Search fixtures

Recorded responses that the search fakes (SPEC §10.4) read, and that the real clients'
parsers and `httptest` servers use. Files hold the upstream format unchanged. Refresh them only with
`go test ./internal/search -run Golden -record` (records Deezer for every golden query; Last.fm recording comes with its real client) and `go test ./internal/audio -run Recorded -record` (yt-dlp output for "Queen Bohemian Rhapsody": songs, videos, and a resolve of the first video); never hand-edit a recorded file to change behavior.

File names come from `search.FixtureKey`: lowercase, with each run of characters that aren't letters or digits
replaced by `-`. It does no Unicode normalization, so write accented queries in composed form (NFC, `é` not `e`+accent). It is deliberately not the search normalization, so retuning that never renames fixtures.

| Path | Content | Read by |
|---|---|---|
| `deezer/<key(query)>.json` | Deezer `/search` response: `{"data":[{id,title,duration,rank,isrc?,artist:{name},album:{title}}]}` | `deezer.Fake` (`Track(id)` scans all files) |
| `lastfm/<key(artist + " " + title)>.json` | Last.fm `track.getInfo` response: `{"track":{"listeners":"<n>",...}}` | `lastfm.Fake` |
| `ytdlp/songs/<key(query)>.jsonl` | yt-dlp output for `audio.infoTemplate` (`{webpage_url,title,uploader,artists,duration}`; hand-written files use a `--dump-json` subset) for a YouTube Music "Songs" search, one object per line | `audio.FakeSearch.SearchSongs` |
| `ytdlp/videos/<key(query)>.jsonl` | same, for a regular YouTube search | `audio.FakeSearch.SearchVideos` |
| `ytdlp/resolve/<key(url)>.json` | same, for one URL | `audio.FakeSearch.Resolve` |

A missing file means "no results" (Last.fm: 0 listeners), except `Resolve` and `Track`, which return a not-found error.

## Hand-written (PLAN 1.1)

These fixtures were written by hand, not recorded. IDs and URLs are made up. Replace them with recorded fixtures in PLAN 2.7.

- `deezer/daft-punk-harder-better-faster-stronger.json`
- `lastfm/daft-punk-harder-better-faster-stronger.json`
- `lastfm/daft-punk-harder-better-faster-stronger-alive-2007.json`
- `ytdlp/songs/daft-punk-harder-better-faster-stronger.jsonl`
- `ytdlp/videos/daft-punk-harder-better-faster-stronger.jsonl`
- `ytdlp/resolve/https-music-youtube-com-watch-v-hbfssong001.json`
