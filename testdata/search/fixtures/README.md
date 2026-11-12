# Search fixtures

Recorded responses that the search fakes (SPEC §10.4) read, and that the real clients'
parsers and `httptest` servers use. Recorded files hold the upstream format, trimmed to the fields the fakes read. Refresh them only with
`ORPHEUS_LASTFM_KEY=<key> go test ./internal/search -run Golden -record` (records the Deezer search for every golden query, then exactly the Deezer artist top tracks and Last.fm lookups the pipeline makes for them, ~1 min; delete `lastfm/` and `deezer/artist/` first so stale files don't linger) and `go test ./internal/audio -run Recorded -record` (yt-dlp output for "Queen Bohemian Rhapsody": songs, videos, and a resolve of the first video); never hand-edit a recorded file to change behavior.

File names come from `search.FixtureKey`: lowercase, with each run of characters that aren't letters or digits
replaced by `-`. It does no Unicode normalization, so write accented queries in composed form (NFC, `é` not `e`+accent). It is deliberately not the search normalization, so retuning that never renames fixtures.

| Path | Content | Read by |
|---|---|---|
| `deezer/<key(query)>.json` | Deezer `/search` response: `{"data":[{id,title,duration,rank,isrc?,artist:{name},album:{title}}]}` | `deezer.Fake` (`Track(id)` scans all files) |
| `deezer/artist/<key(artist)>.json` | Deezer `/artist/{id}/top` response, same shape (`{"data":[]}` when no artist has that name) | `deezer.Fake.ArtistTop` |
| `lastfm/<key(artist + " " + song name)>.json` | Last.fm `track.getInfo` response: `{"track":{"listeners":"<n>","artist":{"name":...}}}` | `lastfm.Fake` |
| `lastfm/search/<key(query)>.json` | Last.fm `track.search` response: `{"results":{"trackmatches":{"track":[{name,artist,listeners}]}}}` | `lastfm.Fake.TrackArtists` |
| `ytdlp/songs/<key(query)>.jsonl` | yt-dlp output for `audio.infoTemplate` (`{webpage_url,title,uploader,artists,duration}`; hand-written files use a `--dump-json` subset) for a YouTube Music "Songs" search, one object per line | `audio.FakeSearch.SearchSongs` |
| `ytdlp/videos/<key(query)>.jsonl` | same, for a regular YouTube search | `audio.FakeSearch.SearchVideos` |
| `ytdlp/resolve/<key(url)>.json` | same, for one URL | `audio.FakeSearch.Resolve` |

A missing file means "no results" (Last.fm: 0 listeners), except `Resolve` and `Track`, which return a not-found error.

Golden queries marked `"audio": true` also get `ytdlp/songs|videos/<key(artist + " " + title)>.jsonl` from that golden `-record` run: live InnerTube results (top 5 per search) written in the yt-dlp shape above.

## Hand-written (PLAN 1.1)

These fixtures were written by hand, not recorded, and the URLs are made up. The Deezer and Last.fm Daft Punk files were replaced by recorded ones in PLAN 2.7. The yt-dlp ones stay because the pipeline tests play this made-up audio (golden recording covers the catalog only).

- `ytdlp/songs/daft-punk-harder-better-faster-stronger.jsonl`
- `ytdlp/videos/daft-punk-harder-better-faster-stronger.jsonl`
- `ytdlp/resolve/https-music-youtube-com-watch-v-hbfssong001.json`
