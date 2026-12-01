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
(see [Setup](#setup), about five minutes).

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
missing or wrong.

## Setup

This is the same walkthrough the wizard gives you.

1. Open the Discord Developer Portal at <https://discord.com/developers/applications> and sign
   in with your Discord account.
2. Click **New Application** (top right).

   ![The Applications page with the New Application button at the top right](docs/images/portal-1-new-application.png)

   Type a name such as Orpheus, tick the box to accept the terms, and click **Create**.
   Discord may ask you to solve a captcha.

   ![The Create a new app dialog with the name filled in and the terms box ticked](docs/images/portal-2-create.png)

3. In the menu on the left, click **Bot**.
4. Click **Reset Token**, then **Yes, do it!** If your account has two-factor authentication,
   Discord asks for your code first.

   ![The Reset Bot's Token dialog on the Bot page](docs/images/portal-3-reset-token.png)

   Then click **Copy** under the new token. The token is like a password for your bot: don't
   share it with anyone. Put it in `orpheus.env` as `DISCORD_TOKEN=<your token>`. Discord shows
   the token only once; if you lose it, click **Reset Token** again.

   ![The Bot page showing a new token (hidden here) with the Copy button below it](docs/images/portal-4-copy-token.png)

5. Optional: further down the same page, **Message Content Intent** is only needed for typed
   commands like `!play`. Slash commands such as `/play` work without it, so you can leave it off.
6. Add the bot to your server. In the menu on the left, click **General Information** and copy the
   **Application ID**.

   ![The General Information page with the Application ID (hidden here) and its Copy button](docs/images/portal-5-application-id.png)

   Then open this link with your ID in place of `APP_ID`, choose your server under
   **Add to server**, and click **Continue**, then **Authorize**:

   ```
   https://discord.com/oauth2/authorize?client_id=APP_ID&scope=bot+applications.commands&permissions=3165184
   ```

   ![Discord's screen for adding the bot to a server](docs/images/portal-6-authorize.png)

   You need the Manage Server permission on that server. The link gives the bot only what it
   needs: View Channels, Send Messages, Embed Links, Connect, and Speak. If Discord offers to open
   the desktop app, either app works.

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

## Troubleshooting

Orpheus writes what it's doing to the terminal it runs in (with Docker:
`docker compose logs orpheus`). For more detail, set `ORPHEUS_LOG_LEVEL=debug` in `orpheus.env`
and restart. The log never shows your token.

### Your computer won't run Orpheus

Windows or macOS may block the program the first time because it isn't signed. See
[Quick start](#quick-start-windows-linux-or-macos) step 2. On Linux, if the terminal says
"permission denied", run `chmod +x orpheus` and try again.

If Orpheus stops at startup saying ffmpeg isn't available on macOS, run `brew install ffmpeg` and
start it again.

### Discord rejects the token

The wizard says "Discord didn't accept that token", or Orpheus never logs "Orpheus is online"
and stops with an error starting "connect to Discord" or "register slash commands". The token was cut off when you copied it, or it was reset since. Go to the
**Bot** page, click **Reset Token**, copy the new token, and replace the `DISCORD_TOKEN=` line in
`orpheus.env` (keep it on one line, with no quotes or spaces). Then start Orpheus again.

If Orpheus says it needs a token (it says this instead of starting the wizard when there's no
terminal, as under Docker), it didn't find `orpheus.env`: the file must be in the folder you
run Orpheus from, or with Docker, next to `docker-compose.yml`.

### The slash commands don't show up

Check that the bot is in your server's member list. If it isn't, open the invite link from
[Setup](#setup) step 6 again. The link must include `applications.commands`. Discord can take a
minute to show new commands; restarting your Discord app helps.

### The bot can't join or doesn't play sound

If `/play` answers "I couldn't join your voice channel", the bot isn't allowed into that channel.
In Discord, right-click the voice channel, choose **Edit Channel**, then **Permissions**, and give
Orpheus (or one of its roles) **View Channel**, **Connect**, and **Speak**. Check the channel's
category too, because channels inherit from it. A full channel (user limit reached) also keeps the
bot out.

If the bot joins but you hear nothing:

- Make sure the bot has **Speak** in that channel, and isn't server-muted (right-click the bot in
  the channel).
- Check that you haven't turned the bot's user volume down (right-click it, **User Volume**).
- If the channel is a Stage, a moderator has to make the bot a speaker.

### A song won't play

"I found that song but couldn't find audio for it" means the song is in the catalog but nothing
on YouTube Music matched it. Try a different search, or paste a link to the song.

"Skipped …: I couldn't play its audio" means YouTube refused or failed to send the audio. Common
causes:

- **yt-dlp is out of date.** YouTube changes often and yt-dlp keeps up. Orpheus updates the
  yt-dlp it downloaded at startup and once a day, so restarting Orpheus usually fixes it. If you
  installed yt-dlp yourself, Orpheus uses yours and leaves it alone: update it with
  `yt-dlp -U` or your package manager.
- **The video is blocked** where Orpheus runs, for example by region or age. Pick another match
  with **Not this one?**.
- **YouTube is blocking your server.** YouTube often refuses servers in data centers (cloud hosts
  and VPSes) and asks them to "sign in to confirm you're not a bot". The log shows this message.
  Orpheus works best on a home connection.

If searches are slow (many seconds each), the machine's IPv6 connection may be broken. Orpheus
detects this and switches to IPv4 on its own; the log says when it does.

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

To publish the Docker image, log in once with `docker login ghcr.io` (username: your GitHub name,
password: a token with the `write:packages` scope), then run `scripts/docker-push.ps1 v1.2.3` (or
`scripts/docker-push.sh v1.2.3`). It builds for x86-64 and ARM64 and pushes `:v1.2.3` and `:latest`.
Run it after the GitHub release: it only pushes a tag that release created, checked out at that tag.
After the first push, make the package public in its GitHub settings so others can pull it.

`scripts/release-both.ps1 v1.2.3` (or `scripts/release-both.sh v1.2.3`) runs both: the GitHub
release first, then the Docker image.

## License

AGPL-3.0. See [LICENSE](LICENSE).
