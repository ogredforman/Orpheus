package audio

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

var record = flag.Bool("record", false, "run the real yt-dlp for recordQuery and save its output as fixtures (SPEC §10.4)")

// recordQuery is the query whose yt-dlp output is recorded; the Daft Punk fixtures are hand-written.
const recordQuery = "Queen Bohemian Rhapsody"

func TestArgs(t *testing.T) {
	tests := []struct {
		name string
		got  []string
		want []string
	}{
		{"songs", songsArgs("AC/DC & you", 5), []string{"-i", "-I", "1:5", "--extractor-args", "youtube:player_skip=js",
			"--", "https://music.youtube.com/search?q=AC%2FDC+%26+you#songs"}},
		{"songs default limit", songsArgs("x", 0), []string{"-i", "-I", "1:10", "--extractor-args", "youtube:player_skip=js",
			"--", "https://music.youtube.com/search?q=x#songs"}},
		{"videos", videosArgs("-v daft punk", 3), []string{"-i", "--flat-playlist", "--", "ytsearch3:-v daft punk"}},
		{"resolve", resolveArgs("-https://x"), []string{"--no-playlist", "-I", "1", "--extractor-args", "youtube:player_skip=js", "--", "-https://x"}},
	}
	for _, tt := range tests {
		if !slices.Equal(tt.got, tt.want) {
			t.Errorf("%s args = %q, want %q", tt.name, tt.got, tt.want)
		}
	}
}

func TestDecodeInfos(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		limit   int
		want    []search.AudioRef
		wantErr bool
	}{
		{"artists win over uploader", `{"webpage_url":"u","title":"t","uploader":"X - Topic","artists":["A","B"],"duration":181}`, 0,
			[]search.AudioRef{{URL: "u", Title: "t", Uploader: "A, B", Duration: 181 * time.Second}}, false},
		{"topic suffix stripped", `{"webpage_url":"u","title":"t","uploader":"Queen - Topic","artists":null,"duration":null}`, 0,
			[]search.AudioRef{{URL: "u", Title: "t", Uploader: "Queen"}}, false},
		{"limit", `{"title":"a"}` + "\n" + `{"title":"b"}`, 1, []search.AudioRef{{Title: "a"}}, false},
		{"empty", "", 5, nil, false},
		{"bad json", `{"title":`, 0, nil, true},
	}
	for _, tt := range tests {
		got, err := decodeInfos(strings.NewReader(tt.in), tt.limit)
		if (err != nil) != tt.wantErr || !slices.Equal(got, tt.want) {
			t.Errorf("%s: decodeInfos = %+v, %v; want %+v (err %v)", tt.name, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestLastError(t *testing.T) {
	in := "WARNING: x\nERROR: [generic] nope: Unable to download webpage\n\ntrailing note\n"
	if got := lastError([]byte(in)); got != "ERROR: [generic] nope: Unable to download webpage" {
		t.Errorf("lastError = %q", got)
	}
	if got := lastError(nil); got != "" {
		t.Errorf("lastError(nil) = %q", got)
	}
}

// TestRecorded checks the parsing on real yt-dlp output. With -record it first runs the real
// yt-dlp (the only live call in this package) and overwrites the Queen fixtures.
func TestRecorded(t *testing.T) {
	if *record {
		recordYtDlp(t)
	}
	f := &FakeSearch{Dir: fixtures}
	ctx := context.Background()
	songs, err := f.SearchSongs(ctx, recordQuery, 0)
	if err != nil || len(songs) == 0 {
		t.Fatalf("songs = %v, %v; want recorded results", songs, err)
	}
	if !strings.Contains(songs[0].Title, "Bohemian Rhapsody") {
		t.Errorf("first song title = %q", songs[0].Title)
	}
	videos, err := f.SearchVideos(ctx, recordQuery, 0)
	if err != nil || len(videos) == 0 {
		t.Fatalf("videos = %v, %v; want recorded results", videos, err)
	}
	resolved, err := f.Resolve(ctx, videos[0].URL)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", videos[0].URL, err)
	}
	for _, r := range append(append(songs, videos...), resolved) {
		if !strings.HasPrefix(r.URL, "https://") || r.Title == "" || r.Duration <= 0 ||
			r.Uploader == "" || strings.HasSuffix(r.Uploader, " - Topic") {
			t.Errorf("incomplete AudioRef %+v", r)
		}
	}
}

func recordYtDlp(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	var y YtDlp
	save := func(rel string, args []string) []byte {
		out, err := y.run(ctx, args)
		if err != nil && len(out) == 0 {
			t.Fatalf("record %s: %v", rel, err)
		}
		path := filepath.Join(fixtures, "ytdlp", rel)
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatalf("record %s: %v", rel, err)
		}
		return out
	}
	key := search.FixtureKey(recordQuery)
	save(filepath.Join("songs", key+".jsonl"), songsArgs(recordQuery, 3))
	videos, err := decodeInfos(strings.NewReader(string(save(filepath.Join("videos", key+".jsonl"), videosArgs(recordQuery, 3)))), 1)
	if err != nil || len(videos) == 0 {
		t.Fatalf("recorded videos unusable: %v", err)
	}
	save(filepath.Join("resolve", search.FixtureKey(videos[0].URL)+".json"), resolveArgs(videos[0].URL))
}
