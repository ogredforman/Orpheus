package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

var record = flag.Bool("record", false, "call live InnerTube and rewrite testdata/youtube (SPEC §10.4)")

// fixtures is the fixture root: songs/<key>.json, videos/<key>.json (search.FixtureKey of the query),
// and player/<videoId>.json. README.md there lists the hand-written ones.
const fixtures = "../../testdata/youtube"

// recordQuery is the song TestRecord searches for, resolves, and gets a stream URL for.
const recordQuery = "Queen Bohemian Rhapsody"

type innerRequest struct {
	Query, Params, VideoID string
	Context                struct{ Client struct{ ClientName string } }
}

// fixtureFile maps an InnerTube request to its fixture path under the root, and names the client it should use.
func fixtureFile(urlPath string, body []byte) (file, wantClient string, req innerRequest) {
	_ = json.Unmarshal(body, &req)
	switch path.Base(urlPath) {
	case "visitor_id":
		return "visitor.json", web.name, req
	case "player":
		return filepath.Join("player", req.VideoID+".json"), visionOS.name, req
	}
	switch {
	case req.Params != "":
		return filepath.Join("songs", search.FixtureKey(req.Query)+".json"), webRemix.name, req
	default:
		return filepath.Join("videos", search.FixtureKey(req.Query)+".json"), web.name, req
	}
}

// fixtureServer serves fixtures as InnerTube, failing the test when a request uses the wrong client.
// A missing fixture is an empty response; video id SERVERERR01 is an HTTP 500.
func fixtureServer(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		file, want, req := fixtureFile(r.URL.Path, body)
		if got := req.Context.Client.ClientName; got != want {
			t.Errorf("%s used client %q, want %q", r.URL.Path, got, want)
		}
		if v := r.Header.Get("X-Goog-Visitor-Id"); path.Base(r.URL.Path) == "player" && (v == "" || v == "STALE") {
			w.Write([]byte(`{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"no or stale visitor id"}}`))
			return
		}
		if req.VideoID == "SERVERERR01" {
			http.Error(w, "boom with secret body", http.StatusInternalServerError)
			return
		}
		b, err := os.ReadFile(filepath.Join(fixtures, file))
		if err != nil {
			b = []byte("{}")
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return &Client{HTTP: srv.Client(), BaseURL: srv.URL}
}

// recorder passes requests to live InnerTube and writes each response, pruned, as its fixture.
type recorder struct{ t *testing.T }

func (rec recorder) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	out, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(out))
	file, _, _ := fixtureFile(r.URL.Path, body)
	if file == "visitor.json" { // hand-written: the real id is left out of the repo
		return resp, nil
	}
	b, err := fixtureJSON(file, out)
	if err != nil {
		return nil, err
	}
	dst := filepath.Join(fixtures, file)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(dst, append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	rec.t.Logf("recorded %s (%d → %d bytes)", file, len(out), len(b))
	return resp, nil
}

// keepKeys are the leaves the parser reads. prune keeps them and the objects leading to them, drops
// everything else (visitorData, tracking params), and replaces stream URLs, which hold the caller's IP.
var keepKeys = map[string]bool{
	"videoId": true, "text": true, "simpleText": true, "pageType": true, "status": true, "reason": true,
	"title": true, "author": true, "lengthSeconds": true, "itag": true, "mimeType": true,
}

// fixtureJSON shrinks a live response for its fixture: a search keeps only its result rows (collect
// doesn't care where they sit), each pruned; a player response is pruned whole.
func fixtureJSON(file string, body []byte) ([]byte, error) {
	var v any
	if key := map[string]string{"songs": "musicResponsiveListItemRenderer", "videos": "videoRenderer"}[filepath.Dir(file)]; key != "" {
		rows, err := collect(body, key)
		if err != nil {
			return nil, err
		}
		var contents []any
		for _, raw := range rows {
			var row any
			if err := json.Unmarshal(raw, &row); err != nil {
				return nil, err
			}
			if p, ok := prune(row); ok {
				contents = append(contents, map[string]any{key: p})
			}
		}
		v = map[string]any{"contents": contents}
	} else {
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, err
		}
		v, _ = prune(v)
	}
	return json.Marshal(v)
}

func prune(v any) (any, bool) {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			if keepKeys[k] {
				if _, scalar := child.(string); scalar || isNumber(child) {
					out[k] = child
					continue
				}
			}
			if p, ok := prune(child); ok {
				out[k] = p
			}
		}
		if _, ok := v["url"].(string); ok && v["itag"] != nil {
			out["url"] = fmt.Sprintf("https://redacted.invalid/videoplayback?itag=%v", v["itag"])
		}
		return out, len(out) > 0
	case []any:
		var out []any
		for _, child := range v {
			if p, ok := prune(child); ok {
				out = append(out, p)
			}
		}
		return out, len(out) > 0
	}
	return nil, false
}

func isNumber(v any) bool { _, ok := v.(float64); return ok }

// TestRecord runs the client against live InnerTube and rewrites the recorded fixtures (SPEC §10.4).
// It checks the stream URL answers too, which is what ADR 0001 rests on. Skipped without -record.
func TestRecord(t *testing.T) {
	if !*record {
		t.Skip("live InnerTube; run with -record")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := &Client{HTTP: &http.Client{Transport: recorder{t}}}

	songs, err := c.SearchSongs(ctx, recordQuery, 0)
	if err != nil || len(songs) == 0 {
		t.Fatalf("SearchSongs: %d results, %v", len(songs), err)
	}
	t.Logf("first song: %+v", songs[0])
	if videos, err := c.SearchVideos(ctx, recordQuery, 0); err != nil || len(videos) == 0 {
		t.Errorf("SearchVideos: %d results, %v", len(videos), err)
	} else {
		t.Logf("first video: %+v", videos[0])
	}
	ref, err := c.Resolve(ctx, songs[0].URL)
	if err != nil {
		t.Fatalf("Resolve %s: %v", songs[0].URL, err)
	}
	t.Logf("resolved: %+v", ref)
	id, _ := videoID(ref.URL)
	stream, err := c.StreamURL(ctx, id)
	if err != nil {
		t.Fatalf("StreamURL: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, stream, nil)
	req.Header.Set("Range", "bytes=0-1023")
	req.Header.Set("User-Agent", visionOS.ua)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("fetch stream: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		t.Errorf("fetch stream: HTTP %d", resp.StatusCode)
	}
	if strings.Contains(stream, "redacted") {
		t.Errorf("live stream URL looks redacted: the recorder must not touch responses")
	}
}
