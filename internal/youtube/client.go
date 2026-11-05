package youtube

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

// ErrUnsupported means a URL isn't a YouTube video link; the caller should try another resolver.
var ErrUnsupported = search.ErrUnsupportedURL

// ErrUnplayable means YouTube refused to play a video to the VISIONOS client (sign-in, age, region, made for kids).
var ErrUnplayable = errors.New("video not playable")

// Client is a search.AudioSearch over YouTube's InnerTube API (ADR 0001): WEB_REMIX for YouTube Music
// "Songs" search, WEB for video search, and VISIONOS /player for metadata and stream URLs. The zero value
// talks to YouTube. Set its fields before use; it is then safe for concurrent use.
type Client struct {
	HTTP    *http.Client // nil = http.DefaultClient
	BaseURL string       // replaces https://music.youtube.com and https://www.youtube.com (tests)

	mu      sync.Mutex
	visitor string // X-Goog-Visitor-Id for /player, which refuses requests without one
}

var _ search.AudioSearch = (*Client)(nil)

// innerClient is one InnerTube client identity. Values come from yt-dlp's INNERTUBE_CLIENTS
// (extractor/youtube/_base.py, 2026.10.26); refresh them from there when YouTube rejects one.
type innerClient struct {
	name    string // context.client.clientName
	id      string // X-YouTube-Client-Name
	version string
	ua      string
	host    string
	extra   map[string]any // more context.client fields
}

const desktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var (
	webRemix = innerClient{name: "WEB_REMIX", id: "67", version: "1.20250122.01.00", host: "music.youtube.com", ua: desktopUA}
	web      = innerClient{name: "WEB", id: "1", version: "2.20250122.04.00", host: "www.youtube.com", ua: desktopUA}
	visionOS = innerClient{name: "VISIONOS", id: "101", version: "1.02", host: "www.youtube.com",
		ua:    "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
		extra: map[string]any{"deviceMake": "Apple", "deviceModel": "RealityDevice17,1", "osName": "visionOS", "osVersion": "26.5.23O471"}}
)

// songsParams is YouTube Music's "Songs" search filter.
const songsParams = "EgWKAQIIAWoKEAkQBRAKEAMQBA=="

// maxBody caps a response read; a search page is a few hundred KB.
const maxBody = 16 << 20

// SearchSongs returns up to limit YouTube Music "Songs" results (all on the first page when limit <= 0).
func (c *Client) SearchSongs(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	body, err := c.post(ctx, webRemix, "search", map[string]any{"query": query, "params": songsParams}, "")
	if err != nil {
		return nil, err
	}
	items, err := collect(body, "musicResponsiveListItemRenderer")
	if err != nil {
		return nil, fmt.Errorf("parse song search %q: %w", query, err)
	}
	var out []search.AudioRef
	for _, raw := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		if r, ok := songRef(raw); ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// SearchVideos returns up to limit regular YouTube results (all on the first page when limit <= 0).
func (c *Client) SearchVideos(ctx context.Context, query string, limit int) ([]search.AudioRef, error) {
	body, err := c.post(ctx, web, "search", map[string]any{"query": query}, "")
	if err != nil {
		return nil, err
	}
	items, err := collect(body, "videoRenderer")
	if err != nil {
		return nil, fmt.Errorf("parse video search %q: %w", query, err)
	}
	var out []search.AudioRef
	for _, raw := range items {
		if limit > 0 && len(out) >= limit {
			break
		}
		var v struct {
			VideoID    string
			Title      runs
			OwnerText  runs
			LengthText struct{ SimpleText string }
		}
		if json.Unmarshal(raw, &v) != nil || v.VideoID == "" {
			continue
		}
		out = append(out, search.AudioRef{
			URL:      watchURL(v.VideoID),
			Title:    v.Title.text(),
			Uploader: uploader(v.OwnerText.first()),
			Duration: parseClock(v.LengthText.SimpleText),
		})
	}
	return out, nil
}

// Resolve reads a YouTube or YouTube Music video link's metadata. Other URLs return ErrUnsupported.
func (c *Client) Resolve(ctx context.Context, u string) (search.AudioRef, error) {
	id, err := videoID(u)
	if err != nil {
		return search.AudioRef{}, err
	}
	p, err := c.player(ctx, id)
	if err != nil {
		return search.AudioRef{}, err
	}
	secs, _ := strconv.Atoi(p.VideoDetails.LengthSeconds)
	stream, _ := bestAudio(p, id) // the same response has it; without one playback uses yt-dlp
	return search.AudioRef{
		URL:      watchURL(id),
		Title:    p.VideoDetails.Title,
		Uploader: uploader(p.VideoDetails.Author),
		Duration: time.Duration(secs) * time.Second,
		Stream:   stream,
	}, nil
}

// StreamURL returns a direct audio URL for a video, preferring Opus (itag 251), that ffmpeg can read
// as is. It expires after a few hours (its expire parameter).
// Links other than YouTube's return ErrUnsupported.
func (c *Client) StreamURL(ctx context.Context, ref search.AudioRef) (string, error) {
	id, err := videoID(ref.URL)
	if err != nil {
		return "", err
	}
	p, err := c.player(ctx, id)
	if err != nil {
		return "", err
	}
	return bestAudio(p, id)
}

// bestAudio picks the plain audio URL of a /player response, Opus (itag 251) first.
func bestAudio(p playerResponse, videoID string) (string, error) {
	best, ciphered := "", false
	for _, f := range p.StreamingData.AdaptiveFormats {
		if !strings.HasPrefix(f.MimeType, "audio/") {
			continue
		}
		if f.URL == "" {
			ciphered = ciphered || f.SignatureCipher != ""
			continue
		}
		if f.Itag == 251 {
			return f.URL, nil
		}
		if best == "" {
			best = f.URL
		}
	}
	switch {
	case best != "":
		return best, nil
	case ciphered:
		return "", fmt.Errorf("youtube player %s: audio needs signature deciphering: %w", videoID, ErrUnplayable)
	default:
		return "", fmt.Errorf("youtube player %s: no audio formats: %w", videoID, ErrUnplayable)
	}
}

type playerResponse struct {
	PlayabilityStatus struct{ Status, Reason string }
	VideoDetails      struct{ Title, Author, LengthSeconds string }
	StreamingData     struct {
		AdaptiveFormats []struct {
			Itag                           int
			MimeType, URL, SignatureCipher string
		}
	}
}

func (c *Client) player(ctx context.Context, id string) (playerResponse, error) {
	visitor, cached, err := c.visitorID(ctx)
	if err != nil {
		return playerResponse{}, err
	}
	p, err := c.playerOnce(ctx, id, visitor)
	if !errors.Is(err, errLoginRequired) {
		return p, err
	}
	c.mu.Lock()
	if c.visitor == visitor {
		c.visitor = ""
	}
	c.mu.Unlock()
	if !cached { // a fresh id was refused too: the video itself needs sign-in
		return p, err
	}
	if visitor, _, err = c.visitorID(ctx); err != nil { // maybe a stale id: retry once with a new one
		return playerResponse{}, err
	}
	return c.playerOnce(ctx, id, visitor)
}

// errLoginRequired wraps ErrUnplayable for a LOGIN_REQUIRED status, which a stale visitor id can cause.
var errLoginRequired = fmt.Errorf("login required: %w", ErrUnplayable)

func (c *Client) playerOnce(ctx context.Context, id, visitor string) (playerResponse, error) {
	body, err := c.post(ctx, visionOS, "player", map[string]any{"videoId": id, "contentCheckOk": true, "racyCheckOk": true}, visitor)
	if err != nil {
		return playerResponse{}, err
	}
	var p playerResponse
	if err := json.Unmarshal(body, &p); err != nil {
		return playerResponse{}, fmt.Errorf("parse youtube player %s: %w", id, err)
	}
	if s := p.PlayabilityStatus; s.Status != "OK" {
		cause := ErrUnplayable
		if s.Status == "LOGIN_REQUIRED" {
			cause = errLoginRequired
		}
		return playerResponse{}, fmt.Errorf("youtube player %s: %s %q: %w", id, s.Status, s.Reason, cause)
	}
	return p, nil
}

// visitorID returns the cached visitor id (cached = true), fetching one when there is none.
func (c *Client) visitorID(ctx context.Context) (id string, cached bool, err error) {
	c.mu.Lock()
	v := c.visitor
	c.mu.Unlock()
	if v != "" {
		return v, true, nil
	}
	body, err := c.post(ctx, web, "visitor_id", map[string]any{}, "")
	if err != nil {
		return "", false, err
	}
	var r struct{ ResponseContext struct{ VisitorData string } }
	if json.Unmarshal(body, &r) != nil || r.ResponseContext.VisitorData == "" {
		return "", false, errors.New("youtube visitor_id: no visitor data in response")
	}
	c.mu.Lock()
	c.visitor = r.ResponseContext.VisitorData
	c.mu.Unlock()
	return r.ResponseContext.VisitorData, false, nil
}

// post sends one InnerTube request. Errors never carry the response body: stream URLs in it hold the caller's IP.
func (c *Client) post(ctx context.Context, ic innerClient, endpoint string, body map[string]any, visitor string) ([]byte, error) {
	client := map[string]any{"clientName": ic.name, "clientVersion": ic.version, "hl": "en", "gl": "US"}
	for k, v := range ic.extra {
		client[k] = v
	}
	body["context"] = map[string]any{"client": client}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	base := cmp.Or(c.BaseURL, "https://"+ic.host)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", ic.ua)
	req.Header.Set("X-YouTube-Client-Name", ic.id)
	req.Header.Set("X-YouTube-Client-Version", ic.version)
	req.Header.Set("Origin", "https://"+ic.host)
	if visitor != "" {
		req.Header.Set("X-Goog-Visitor-Id", visitor)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("youtube %s %s: %w", ic.name, endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("youtube %s %s: HTTP %d", ic.name, endpoint, resp.StatusCode)
	}
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("youtube %s %s: %w", ic.name, endpoint, err)
	}
	return out, nil
}

// runs is InnerTube's formatted text.
type runs struct {
	Runs []struct {
		Text               string
		NavigationEndpoint struct {
			WatchEndpoint  struct{ VideoID string }
			BrowseEndpoint struct {
				BrowseEndpointContextSupportedConfigs struct {
					BrowseEndpointContextMusicConfig struct{ PageType string }
				}
			}
		}
	}
}

func (r runs) text() string {
	var b strings.Builder
	for _, run := range r.Runs {
		b.WriteString(run.Text)
	}
	return b.String()
}

func (r runs) first() string {
	if len(r.Runs) == 0 {
		return ""
	}
	return r.Runs[0].Text
}

// songRef reads one YouTube Music song row: column 0 is the title, column 1 "Artist • Album • 3:45".
func songRef(raw json.RawMessage) (search.AudioRef, bool) {
	var s struct {
		FlexColumns []struct {
			MusicResponsiveListItemFlexColumnRenderer struct{ Text runs }
		}
		PlaylistItemData struct{ VideoID string }
	}
	if json.Unmarshal(raw, &s) != nil || len(s.FlexColumns) < 2 {
		return search.AudioRef{}, false
	}
	title := s.FlexColumns[0].MusicResponsiveListItemFlexColumnRenderer.Text
	id := s.PlaylistItemData.VideoID
	if id == "" && len(title.Runs) > 0 {
		id = title.Runs[0].NavigationEndpoint.WatchEndpoint.VideoID
	}
	if id == "" {
		return search.AudioRef{}, false
	}
	meta := s.FlexColumns[1].MusicResponsiveListItemFlexColumnRenderer.Text.Runs
	var artists []string
	for _, r := range meta {
		if r.NavigationEndpoint.BrowseEndpoint.BrowseEndpointContextSupportedConfigs.BrowseEndpointContextMusicConfig.PageType == "MUSIC_PAGE_TYPE_ARTIST" {
			artists = append(artists, r.Text)
		}
	}
	if len(artists) == 0 { // an artist without a channel link: the first plain part
		for _, r := range meta {
			if t := strings.TrimSpace(r.Text); t != "" && t != "•" && t != "Song" {
				artists = append(artists, t)
				break
			}
		}
	}
	var d time.Duration
	if len(meta) > 0 {
		d = parseClock(meta[len(meta)-1].Text)
	}
	return search.AudioRef{URL: musicURL(id), Title: title.text(), Uploader: strings.Join(artists, ", "), Duration: d}, true
}

// collect returns every value stored under key anywhere in body, in document order. Matching values
// aren't searched further. Walking by key rather than by path survives YouTube moving its wrappers.
func collect(body []byte, key string) ([]json.RawMessage, error) {
	type frame struct{ obj, wantKey bool }
	dec := json.NewDecoder(bytes.NewReader(body))
	var stack []frame
	var out []json.RawMessage
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		var top *frame
		if len(stack) > 0 {
			top = &stack[len(stack)-1]
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '}' || d == ']' {
				stack = stack[:len(stack)-1]
				continue
			}
			if top != nil && top.obj {
				top.wantKey = true // this container is the value; a key comes next
			}
			stack = append(stack, frame{obj: d == '{', wantKey: true})
			continue
		}
		switch {
		case top == nil || !top.obj:
		case top.wantKey && tok == key:
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, err
			}
			out = append(out, raw)
		case top.wantKey:
			top.wantKey = false
		default:
			top.wantKey = true
		}
	}
}

// videoID extracts the 11-character id from a YouTube or YouTube Music video link.
func videoID(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	host := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), "m.")
	var id string
	switch host {
	case "youtu.be":
		id = strings.Trim(u.Path, "/")
	case "youtube.com", "music.youtube.com":
		if u.Path == "/watch" {
			id = u.Query().Get("v")
		} else if p := strings.Split(strings.Trim(u.Path, "/"), "/"); len(p) == 2 && (p[0] == "shorts" || p[0] == "live" || p[0] == "embed") {
			id = p[1]
		}
	}
	if !validID(id) {
		return "", fmt.Errorf("%w: %s", ErrUnsupported, raw)
	}
	return id, nil
}

func validID(id string) bool {
	if len(id) != 11 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func watchURL(id string) string { return "https://www.youtube.com/watch?v=" + id }
func musicURL(id string) string { return "https://music.youtube.com/watch?v=" + id }

// uploader drops the " - Topic" suffix of YouTube's auto-generated artist channels, as the yt-dlp path does.
func uploader(s string) string { return strings.TrimSuffix(s, " - Topic") }

// parseClock reads "3:45" or "1:02:03"; anything else is 0.
func parseClock(s string) time.Duration {
	var total int
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0
		}
		total = total*60 + n
	}
	return time.Duration(total) * time.Second
}
