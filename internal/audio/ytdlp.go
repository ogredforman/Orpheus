package audio

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// infoTemplate makes yt-dlp print one small JSON object per result instead of the full
// --dump-json object, which carries every format and runs to hundreds of KB.
const infoTemplate = "%(.{webpage_url,title,uploader,artists,duration})j"

// defaultLimit is the result count when a caller passes limit <= 0.
const defaultLimit = 10

// YtDlp is the real search.AudioSearch, running the yt-dlp executable (SPEC §7.1 steps 8–9).
// The zero value runs yt-dlp from PATH. It is safe for concurrent use.
type YtDlp struct {
	Path  string // yt-dlp executable; "" means "yt-dlp" from PATH
	Deno  string // Deno executable for YouTube's JS challenges; "" lets yt-dlp find it on PATH
	Route *Route // adds --force-ipv4 when IPv6 is broken; nil adds nothing
}

var _ search.AudioSearch = (*YtDlp)(nil)

// StreamURL returns "": getting a direct URL from yt-dlp costs a full extraction, the delay the
// native client avoids, so Streamer pipes yt-dlp's download instead.
func (y *YtDlp) StreamURL(context.Context, search.AudioRef) (string, error) { return "", nil }

// SearchSongs searches YouTube Music "Songs". Flat results there carry no duration or artist,
// so each result is fully extracted (about 2 s apiece; see PLAN Parked).
func (y *YtDlp) SearchSongs(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	return y.list(ctx, songsArgs(query, limit), limit)
}

// SearchVideos searches regular YouTube; its flat results already carry duration and uploader.
func (y *YtDlp) SearchVideos(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	return y.list(ctx, videosArgs(query, limit), limit)
}

// Resolve reads the metadata for a URL on any yt-dlp-supported site. For a playlist link it
// returns the first item (playlists are SPEC §8 [L]).
func (y *YtDlp) Resolve(ctx context.Context, u string) (search.AudioRef, error) {
	out, err := y.run(ctx, resolveArgs(u))
	if err != nil {
		return search.AudioRef{}, err
	}
	refs, err := decodeInfos(bytes.NewReader(out), 1)
	if err != nil {
		return search.AudioRef{}, fmt.Errorf("parse yt-dlp output for %s: %w", u, err)
	}
	if len(refs) == 0 {
		return search.AudioRef{}, fmt.Errorf("resolve %s: %w", u, ErrNotFound)
	}
	return refs[0], nil
}

func (y *YtDlp) list(ctx context.Context, args []string, limit int) ([]search.AudioRef, error) {
	out, err := y.run(ctx, args)
	if err != nil && (len(out) == 0 || ctx.Err() != nil) {
		return nil, err
	}
	// With -i, one unavailable result makes yt-dlp exit non-zero but still print the rest.
	refs, perr := decodeInfos(bytes.NewReader(out), limit)
	if perr != nil {
		return nil, fmt.Errorf("parse yt-dlp output: %w", perr)
	}
	return refs, nil
}

func songsArgs(query string, limit int) []string {
	return []string{"-i", "-I", "1:" + strconv.Itoa(cmp.Or(max(limit, 0), defaultLimit)),
		"--extractor-args", "youtube:player_skip=js", // metadata only; the JS player is needed just for streams
		"--", "https://music.youtube.com/search?q=" + url.QueryEscape(query) + "#songs"}
}

func videosArgs(query string, limit int) []string {
	return []string{"-i", "--flat-playlist",
		"--", "ytsearch" + strconv.Itoa(cmp.Or(max(limit, 0), defaultLimit)) + ":" + query}
}

func resolveArgs(u string) []string {
	return []string{"--no-playlist", "-I", "1", "--extractor-args", "youtube:player_skip=js", "--", u}
}

// run executes yt-dlp with the shared flags before args and returns its stdout. A failure's
// error carries yt-dlp's last ERROR line.
func (y *YtDlp) run(ctx context.Context, args []string) ([]byte, error) {
	full := []string{"--ignore-config", "--no-warnings", "-O", infoTemplate}
	if y.Deno != "" {
		full = append(full, "--js-runtimes", "deno:"+y.Deno)
	}
	full = append(full, y.Route.args()...)
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, cmp.Or(y.Path, "yt-dlp"), full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second // don't hang on pipes held open by a lingering Deno child
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("yt-dlp: %w", ctx.Err())
		}
		if msg := lastError(stderr.Bytes()); msg != "" {
			return out, fmt.Errorf("yt-dlp: %s: %w", msg, err)
		}
		return out, fmt.Errorf("yt-dlp: %w", err) // e.g. not installed
	}
	return out, nil
}

// lastError returns yt-dlp's last "ERROR:" line, else its last non-empty stderr line (capped),
// else "".
func lastError(stderr []byte) string {
	var last, lastErr string
	sc := bufio.NewScanner(bytes.NewReader(stderr))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			last = line
			if strings.HasPrefix(line, "ERROR:") {
				lastErr = line
			}
		}
	}
	msg := cmp.Or(lastErr, last)
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300]) + "…" // titles in errors may be non-Latin
	}
	return msg
}
