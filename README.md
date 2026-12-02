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

Orpheus has only been tested on Ubuntu. The Windows, macOS, and Docker builds should work too,
but nobody has tried them yet. If something doesn't work on your system, please
[open an issue](https://github.com/ogredforman/Orpheus/issues) and say what you ran and what happened.

1. Download the archive for your system from the [releases page](https://github.com/ogredforman/Orpheus/releases), for example
   `orpheus-windows-amd64.zip` or `orpheus-linux-arm64.tar.gz`, and unpack it into a folder of
   its own. `SHA256SUMS` on the same page lets you check the download.
   The latest release is [v0.1.0](https://github.com/ogredforman/Orpheus/releases/tag/v0.1.0).
   On a server without a browser, download and unpack it from the terminal instead (on an ARM machine such as a
   Raspberry Pi, change `amd64` to `arm64` in both lines):

   ```sh
   mkdir orpheus && cd orpheus
   curl -fsSLO https://github.com/ogredforman/Orpheus/releases/latest/download/orpheus-linux-amd64.tar.gz
   tar -xzf orpheus-linux-amd64.tar.gz
   ```

   On macOS, install ffmpeg first with [Homebrew](https://brew.sh): `brew install ffmpeg`.
   Orpheus downloads its other helper tools itself, but there's no ffmpeg download it can use on
   macOS.
2. Run it from a terminal in that folder (`./orpheus`, or `orpheus.exe` on Windows, where you can
   also double-click it). Orpheus isn't signed by Apple or Microsoft, so the first run may be blocked:
   - **Windows** says "Windows protected your PC": click **More info**, then **Run anyway**.
   - **macOS** says Apple "could not verify" orpheus: in the same terminal, run
     `xattr -d com.apple.quarantine orpheus`, then `./orpheus` again. (This only happens if
     you downloaded it with a browser.)
3. The setup wizard walks you through creating your bot on Discord's Developer Portal, checks
   your token, saves it to `orpheus.env`, and gives you a link to add the bot to your server.
4. Orpheus then starts. The first time, it downloads its helper tools (yt-dlp and Deno, plus
   ffmpeg except on macOS) and checks them against their published checksums. If they're already installed on
   your system, it uses those instead.

Next time you just run the program again; it reads the token from `orpheus.env`.
Keep that file private: it holds your bot's token.

## Quick start: Docker

Docker has no terminal for the wizard, so you create the bot yourself first
(see [Setup](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#setup), about five minutes).

```sh
mkdir orpheus && cd orpheus
curl -fsSLO https://raw.githubusercontent.com/ogredforman/Orpheus/main/docker-compose.yml
echo "DISCORD_TOKEN=<your token>" > orpheus.env
docker compose up -d
```

The first start downloads the image (`ghcr.io/ogredforman/orpheus`, for x86-64 and ARM64). To
update later, run `docker compose pull && docker compose up -d`. Put only the settings you need in
`orpheus.env`: an empty line like `ORPHEUS_DATA_DIR=` overrides the image's defaults.

The image already contains yt-dlp, ffmpeg, and Deno. The database lives in the `orpheus-data`
volume, mounted at `/data`.

If the container keeps restarting, run `docker compose logs orpheus`. Usually `DISCORD_TOKEN` is
missing or wrong. [Troubleshooting](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#troubleshooting) has more.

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

## More help

The [self-hosting guide](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md) has the rest:

- [Setup](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#setup): creating your bot on Discord step by step, with screenshots.
- [Troubleshooting](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#troubleshooting): what to do when something doesn't work.
- [Configuration](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#configuration): every setting in `orpheus.env`.
- [Your own Last.fm key](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#your-own-lastfm-key): free, and makes Orpheus pick the right song more often.
- [Building from source](https://github.com/ogredforman/Orpheus/blob/main/docs/SELF-HOSTING.md#building-from-source): building and releasing Orpheus yourself.

## License

AGPL-3.0. See [LICENSE](LICENSE).
