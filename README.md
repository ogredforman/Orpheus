# Orpheus

Orpheus is a self-hosted Discord music bot whose search finds the song you meant.

Most music bots send what you type straight to YouTube, which ranks videos, not songs, so you
get the live version, a cover, or a lyric video. Orpheus first looks the song up in a music
catalog (Deezer, with Last.fm listener counts to judge popularity), picks the original studio
recording unless you asked for "live", "remix", "acoustic" and so on, then plays that exact
recording from YouTube Music. If it still guesses wrong, one click on **Not this one?** shows
the other matches.

You run it yourself: a single program for Windows, Linux, or macOS, or a Docker image. All it
needs is a Discord bot token, and a setup wizard helps you get one. Audio is streamed and never
saved to disk.

## Quick start: Windows, Linux, or macOS

1. Download the archive for your system from the releases page, for example
   `orpheus-windows-amd64.zip` or `orpheus-linux-arm64.tar.gz`, and unpack it into a folder of
   its own. `SHA256SUMS` on the same page lets you check the download.
   (There's no published release yet. Until there is, build the programs yourself with
   `scripts/build.sh` or, on Windows, `scripts/build.ps1`; see [Building](#building-from-source).)
2. Run it from a terminal in that folder (on Windows you can double-click it).
3. The setup wizard walks you through creating your bot on Discord's Developer Portal, checks
   your token, saves it to `orpheus.env`, and gives you a link to add the bot to your server.
4. Orpheus then starts. The first time, it downloads its helper tools (yt-dlp, ffmpeg, and
   Deno) and checks them against their published checksums. If they're already installed on
   your system, it uses those instead.

Next time you just run the program again; it reads the token from `orpheus.env`.
Keep that file private: it holds your bot's token.

## Quick start: Docker

Docker has no terminal for the wizard, so you create the bot yourself first
(see [Setup](#setup), about five minutes).

```sh
git clone https://github.com/ogredforman/Orpheus orpheus && cd orpheus
echo "DISCORD_TOKEN=<your token>" > orpheus.env
docker compose up -d
```

The first start builds the image, which takes a few minutes. Put only the settings you need in
`orpheus.env`: an empty line like `ORPHEUS_DATA_DIR=` overrides the image's defaults.

The image already contains yt-dlp, ffmpeg, and Deno. The database lives in the `orpheus-data`
volume, mounted at `/data`.

If the container keeps restarting, run `docker compose logs orpheus`. Usually `DISCORD_TOKEN` is
missing or wrong.

## Setup

This is the same walkthrough the wizard gives you. Screenshots are coming.

1. Open the Discord Developer Portal at <https://discord.com/developers/applications> and sign
   in with your Discord account.
2. Click **New Application** (top right), type a name such as Orpheus, tick the box to accept the
   terms, and click **Create**.
3. In the menu on the left, click **Bot**.
4. Click **Reset Token**, then **Yes, do it!**, then **Copy**. The token is like a password for
   your bot: don't share it with anyone. Put it in `orpheus.env` as `DISCORD_TOKEN=<your token>`.
5. Optional: further down the same page, **Message Content Intent** is only needed for typed
   commands like `!play`. Slash commands such as `/play` work without it, so you can leave it off.
6. Add the bot to your server. In the menu on the left, click **General Information** and copy the
   **Application ID**. Then open this link with your ID in place of `APP_ID`, choose your server,
   and click **Authorize**:

   ```
   https://discord.com/oauth2/authorize?client_id=APP_ID&scope=bot+applications.commands&permissions=3164160
   ```

   This gives the bot only what it needs: View Channels, Send Messages, Embed Links, Connect,
   and Speak.

If Discord later rejects the token (for example after you click **Reset Token** again), copy the
new token into `orpheus.env` and restart Orpheus.

## Using it

Join a voice channel and type `/play` followed by a song. Suggestions appear as you type.

| Command | What it does |
|---|---|
| `/play <song>` | Play a song, or add it to the queue. Accepts a song name, an artist, or a link. |
| `/pause`, `/resume` | Pause or resume the music. |
| `/skip` | Skip to the next song. |
| `/stop` | Stop the music, clear the queue, and leave. |
| `/queue show` | See what's playing and what's next. |
| `/queue move`, `/queue swap` | Reorder the queue. |
| `/history` | See recently played songs and queue one again. |
| `/settings timeouts <alone> <idle>` | Set how many minutes Orpheus waits before leaving when nobody else is in the channel (default 2) or nothing is playing (default 5). Needs the Manage Server permission. |

## Configuration

Orpheus reads settings from environment variables, then from `orpheus.env` in the folder you run
it from. Environment variables win. `orpheus.env.example` lists them all with comments.

| Setting | Required | What it is | Default |
|---|---|---|---|
| `DISCORD_TOKEN` | Yes | Your bot's token from the Developer Portal. | none |
| `ORPHEUS_LASTFM_KEY` | No | Your Last.fm API key (see below). Recommended. | none |
| `ORPHEUS_DATA_DIR` | No | Where Orpheus keeps its database. | `data` (Docker: `/data`) |
| `ORPHEUS_TOOLS_DIR` | No | Where downloaded helper tools go. | `<data dir>/tools` (Docker: `/opt/orpheus/tools`) |
| `ORPHEUS_LOG_LEVEL` | No | How much to log: `debug`, `info`, `warn`, or `error`. | `info` |

In `orpheus.env`, write one `KEY=value` per line. Lines starting with `#` are ignored.

### Your own Last.fm key

Orpheus doesn't come with a Last.fm key, so you need your own. Last.fm's listener counts are how
Orpheus tells the hit you meant from an obscure song with the same name. Without a key the bot
still works, but it ranks songs on Deezer alone and picks the wrong one more often. A key is
free and takes a minute:

1. Sign in (or sign up) at <https://www.last.fm>.
2. Go to <https://www.last.fm/api/account/create>, fill in an application name (for example
   Orpheus), and submit. The other fields can stay empty.
3. Copy the **API key** (not the shared secret) into `orpheus.env` as `ORPHEUS_LASTFM_KEY=<key>`,
   or paste it when the wizard asks.

If the key is missing or Last.fm is unreachable, searches still work; they just rank by Deezer alone.

## Building from source

You need Go. The build is pure Go, with no C compiler needed.

```sh
go build ./cmd/orpheus          # for this machine
scripts/build.sh                # all six release binaries into dist/ (Windows: scripts/build.ps1)
go test ./...
```

`orpheus version` prints the version a binary was built from.

To publish a release (needs the [GitHub CLI](https://cli.github.com), logged in), commit
everything and run `scripts/release.ps1 v1.2.3` (or `scripts/release.sh v1.2.3`). It builds all six
binaries, packs each with this README and the license, writes `SHA256SUMS`, and creates the
GitHub release and its tag.

## License

AGPL-3.0. See [LICENSE](LICENSE).
