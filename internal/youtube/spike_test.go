package youtube

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/clock"
)

var record = flag.Bool("record", false, "make live InnerTube calls for the 3.1 spike (SPEC §10.4)")

// spikeQuery is the song the spike searches for and plays.
const spikeQuery = "Queen Bohemian Rhapsody"

// songsParams is YouTube Music's "Songs" search filter.
const songsParams = "EgWKAQIIAWoKEAkQBRAKEAMQBA=="

const desktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type innerClient struct {
	name    string // context.client.clientName
	id      string // X-YouTube-Client-Name
	version string
	ua      string
	extra   map[string]any // more context.client fields
	host    string
}

// spikeClients come from yt-dlp 2026.10.26's INNERTUBE_CLIENTS (extractor/youtube/_base.py).
var spikeClients = []innerClient{
	{name: "VISIONOS", id: "101", version: "1.02", host: "www.youtube.com",
		ua:    "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
		extra: map[string]any{"deviceMake": "Apple", "deviceModel": "RealityDevice17,1", "osName": "visionOS", "osVersion": "26.5.23O471"}},
	{name: "TVHTML5", id: "7", version: "5.20260707", host: "www.youtube.com",
		ua:    "Mozilla/5.0 (SMART-TV; Linux; Tizen 2.4.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/2.4.0 TV Safari/538.1",
		extra: map[string]any{"deviceMake": "Samsung", "deviceModel": "UKS9800", "osName": "Tizen", "osVersion": "2.4.0"}},
	{name: "ANDROID_VR", id: "28", version: "1.62.27", host: "www.youtube.com",
		ua:    "com.google.android.apps.youtube.vr.oculus/1.62.27 (Linux; U; Android 12L; eureka-user Build/SQ3A.220605.009.A1) gzip",
		extra: map[string]any{"deviceMake": "Oculus", "deviceModel": "Quest 3", "androidSdkVersion": 32, "osName": "Android", "osVersion": "12L"}},
	{name: "IOS", id: "5", version: "20.03.02", host: "www.youtube.com",
		ua:    "com.google.ios.youtube/20.03.02 (iPhone16,2; U; CPU iOS 18_2_1 like Mac OS X;)",
		extra: map[string]any{"deviceMake": "Apple", "deviceModel": "iPhone16,2", "osName": "iPhone", "osVersion": "18.2.1.22C161"}},
	{name: "TVHTML5", id: "7", version: "7.20250120.19.00", host: "www.youtube.com",
		ua: "Mozilla/5.0 (ChromiumStylePlatform) Cobalt/Version"},
	{name: "WEB_EMBEDDED_PLAYER", id: "56", version: "1.20250121.00.00", host: "www.youtube.com", ua: desktopUA},
	{name: "WEB", id: "1", version: "2.20250122.04.00", host: "www.youtube.com", ua: desktopUA},
}

var (
	webRemix  = innerClient{name: "WEB_REMIX", id: "67", version: "1.20250122.01.00", host: "music.youtube.com", ua: desktopUA}
	webSearch = spikeClients[len(spikeClients)-1]
)

// call POSTs an InnerTube request and returns the body and how long it took.
func call(ctx context.Context, c innerClient, endpoint, visitor string, body map[string]any) ([]byte, time.Duration, error) {
	client := map[string]any{"clientName": c.name, "clientVersion": c.version, "hl": "en", "gl": "US"}
	for k, v := range c.extra {
		client[k] = v
	}
	body["context"] = map[string]any{"client": client}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+c.host+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(b))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("X-YouTube-Client-Name", c.id)
	req.Header.Set("X-YouTube-Client-Version", c.version)
	req.Header.Set("Origin", "https://"+c.host)
	if visitor != "" {
		req.Header.Set("X-Goog-Visitor-Id", visitor)
	}
	clk := clock.Real()
	start := clk.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	d := clk.Now().Sub(start)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, out)
	}
	return out, d, err
}

// firstString returns the first string value under key, in document order.
func firstString(body []byte, key string) string {
	dec := json.NewDecoder(bytes.NewReader(body))
	want := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		s, ok := tok.(string)
		if want && ok {
			return s
		}
		want = ok && s == key
	}
}

type playerResp struct {
	PlayabilityStatus struct{ Status, Reason string }
	StreamingData     struct {
		AdaptiveFormats []struct {
			Itag            int
			MimeType        string
			URL             string
			SignatureCipher string
		}
		HlsManifestURL string
	}
}

// bestAudio picks an audio-only format, preferring Opus (itag 251), and says how usable its URL is.
func bestAudio(p playerResp) (itag int, mime, url, how string) {
	how = "no audio formats"
	for _, f := range p.StreamingData.AdaptiveFormats {
		if !strings.HasPrefix(f.MimeType, "audio/") || itag == 251 {
			continue
		}
		itag, mime, url = f.Itag, f.MimeType, f.URL
		switch {
		case f.URL == "" && f.SignatureCipher != "":
			how = "cipher (needs player JS)"
		case strings.Contains(f.URL, "&n="):
			how = "plain url, has n param"
		default:
			how = "plain url"
		}
	}
	if itag == 0 && p.StreamingData.HlsManifestURL != "" {
		how = "HLS only"
	}
	return itag, mime, url, how
}

// firstAudio runs ffmpeg on 30 s of url (Opus/Ogg out, like the Streamer) and returns the time to its
// first output bytes and to the end, which shows whether the URL is throttled.
func firstAudio(ctx context.Context, ua, url string) (first, all time.Duration, err error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return 0, 0, err
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-user_agent", ua,
		"-i", url, "-t", "30", "-vn", "-c:a", "libopus", "-b:a", "128k", "-f", "ogg", "pipe:1")
	cmd.WaitDelay = time.Second // a shim (e.g. Chocolatey's) can outlive Kill and hold the pipes
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, 0, err
	}
	clk := clock.Real()
	start := clk.Now()
	if err := cmd.Start(); err != nil {
		return 0, 0, err
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	r := bufio.NewReader(out)
	head := make([]byte, 4)
	if _, err := io.ReadFull(r, head); err != nil {
		return 0, 0, fmt.Errorf("no output: %v: %.300s", err, strings.TrimSpace(stderr.String()))
	}
	first = clk.Now().Sub(start)
	if string(head) != "OggS" {
		return first, 0, fmt.Errorf("output is not Ogg: %q", head)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		return first, 0, err
	}
	return first, clk.Now().Sub(start), nil
}

// TestSpike is PLAN 3.1: can InnerTube search YouTube Music and hand back a playable audio URL
// without signing in, and how fast? Live only with -record; the results are in ADR 0001.
func TestSpike(t *testing.T) {
	if !*record {
		t.Skip("live InnerTube spike; run with -record")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	body, d, err := call(ctx, webRemix, "search", "", map[string]any{"query": spikeQuery, "params": songsParams})
	if err != nil {
		t.Fatalf("music search: %v", err)
	}
	id, visitor := firstString(body, "videoId"), firstString(body, "visitorData")
	t.Logf("WEB_REMIX songs search: %v, first videoId %q, %d bytes", d, id, len(body))
	if id == "" {
		t.Fatalf("no videoId in music search response")
	}

	if vb, d, err := call(ctx, webSearch, "search", visitor, map[string]any{"query": spikeQuery}); err != nil {
		t.Errorf("WEB video search: %v", err)
	} else {
		t.Logf("WEB video search: %v, first videoId %q", d, firstString(vb, "videoId"))
	}

	played := false
	for i, c := range spikeClients {
		b, d, err := call(ctx, c, "player", visitor, map[string]any{"videoId": id, "contentCheckOk": true, "racyCheckOk": true})
		if err != nil {
			t.Logf("%-20s player %v: %v", c.name, d, err)
			continue
		}
		var p playerResp
		if err := json.Unmarshal(b, &p); err != nil {
			t.Logf("%-20s player %v: bad JSON: %v", c.name, d, err)
			continue
		}
		itag, mime, url, how := bestAudio(p)
		t.Logf("%-20s player %v: %s %q, audio itag %d %s: %s", c.name, d, p.PlayabilityStatus.Status, p.PlayabilityStatus.Reason, itag, mime, how)
		if url == "" {
			continue
		}
		first, all, err := firstAudio(ctx, c.ua, url)
		t.Logf("%-20s ffmpeg first Ogg bytes %v, 30 s of audio in %v, err %v", c.name, first, all, err)
		played = played || (i == 0 && err == nil) // ADR 0001 rests on VISIONOS alone
	}
	if !played {
		t.Errorf("%s (spikeClients[0]) gave no URL ffmpeg could play", spikeClients[0].name)
	}

	// One video proves little: run the first client over more songs (YouTube Music hits) and the video search's hit.
	more := []string{firstString(mustSearch(ctx, t, webSearch, spikeQuery), "videoId")}
	for _, q := range []string{"Jason Derulo Trumpets", "Journey Open Arms"} {
		more = append(more, firstString(mustSearch(ctx, t, webRemix, q), "videoId"))
	}
	for _, v := range more {
		b, d, err := call(ctx, spikeClients[0], "player", visitor, map[string]any{"videoId": v, "contentCheckOk": true, "racyCheckOk": true})
		var p playerResp
		if err == nil {
			err = json.Unmarshal(b, &p)
		}
		_, _, url, how := bestAudio(p)
		var first time.Duration
		if err == nil && url != "" {
			first, _, err = firstAudio(ctx, spikeClients[0].ua, url)
		}
		t.Logf("%s %s: player %v %s, %s, ffmpeg first bytes %v, err %v", spikeClients[0].name, v, d, p.PlayabilityStatus.Status, how, first, err)
		if err != nil || url == "" {
			t.Errorf("%s %s: not playable: %s, err %v", spikeClients[0].name, v, how, err)
		}
	}
}

func mustSearch(ctx context.Context, t *testing.T, c innerClient, q string) []byte {
	t.Helper()
	body := map[string]any{"query": q}
	if c.name == webRemix.name {
		body["params"] = songsParams
	}
	b, _, err := call(ctx, c, "search", "", body)
	if err != nil {
		t.Fatalf("search %q: %v", q, err)
	}
	return b
}
