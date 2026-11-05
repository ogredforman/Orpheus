package youtube

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ogredforman/Orpheus/internal/search"
)

func TestSearch(t *testing.T) {
	c := fixtureServer(t)
	ctx := context.Background()
	tests := []struct {
		name   string
		search func(context.Context, string, int) ([]search.AudioRef, error)
		query  string
		limit  int
		want   int // result count; 0 = at least 2
		first  search.AudioRef
	}{
		{"songs", c.SearchSongs, recordQuery, 0, 0, search.AudioRef{URL: "https://music.youtube.com/watch?v=BSTsnWoslP4", Title: "Bohemian Rhapsody", Uploader: "Queen", Duration: 5*time.Minute + 55*time.Second}},
		{"songs limit", c.SearchSongs, recordQuery, 1, 1, search.AudioRef{URL: "https://music.youtube.com/watch?v=BSTsnWoslP4", Title: "Bohemian Rhapsody", Uploader: "Queen", Duration: 5*time.Minute + 55*time.Second}},
		{"videos", c.SearchVideos, recordQuery, 0, 0, search.AudioRef{URL: "https://www.youtube.com/watch?v=fJ9rUzIMcZQ", Title: "Queen – Bohemian Rhapsody (Official Video Remastered)", Uploader: "Queen Official", Duration: 6 * time.Minute}},
		{"videos limit", c.SearchVideos, recordQuery, 3, 3, search.AudioRef{URL: "https://www.youtube.com/watch?v=fJ9rUzIMcZQ", Title: "Queen – Bohemian Rhapsody (Official Video Remastered)", Uploader: "Queen Official", Duration: 6 * time.Minute}},
		{"no fixture", c.SearchSongs, "nothing recorded", 0, -1, search.AudioRef{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refs, err := tt.search(ctx, tt.query, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.want == -1:
				if len(refs) != 0 {
					t.Fatalf("got %d results, want none", len(refs))
				}
				return
			case tt.want == 0 && len(refs) < 2, tt.want > 0 && len(refs) != tt.want:
				t.Fatalf("got %d results, want %d", len(refs), tt.want)
			}
			if refs[0] != tt.first {
				t.Errorf("first = %+v, want %+v", refs[0], tt.first)
			}
			for _, r := range refs {
				if r.URL == "" || r.Title == "" || r.Uploader == "" {
					t.Errorf("incomplete result %+v", r)
				}
			}
		})
	}
}

func TestResolve(t *testing.T) {
	c := fixtureServer(t)
	want := search.AudioRef{URL: "https://www.youtube.com/watch?v=BSTsnWoslP4", Title: "Bohemian Rhapsody", Uploader: "Queen", Duration: 5*time.Minute + 54*time.Second}
	tests := []struct {
		url     string
		want    search.AudioRef
		wantErr error
	}{
		{"https://music.youtube.com/watch?v=BSTsnWoslP4", want, nil},
		{"https://www.youtube.com/watch?v=BSTsnWoslP4&list=RD123&t=30", want, nil},
		{"https://m.youtube.com/watch?v=BSTsnWoslP4", want, nil},
		{"https://youtu.be/BSTsnWoslP4?si=abc", want, nil},
		{"https://youtube.com/shorts/BSTsnWoslP4", want, nil},
		{"https://www.youtube.com/watch?v=AACONLY0001", search.AudioRef{URL: "https://www.youtube.com/watch?v=AACONLY0001", Title: "AAC only", Uploader: "Someone", Duration: 200 * time.Second}, nil},
		{"https://www.youtube.com/watch?v=LOGINREQ001", search.AudioRef{}, ErrUnplayable},
		{"https://soundcloud.com/artist/track", search.AudioRef{}, ErrUnsupported},
		{"https://www.youtube.com/playlist?list=PL123", search.AudioRef{}, ErrUnsupported},
		{"https://www.youtube.com/watch?v=short", search.AudioRef{}, ErrUnsupported},
		{"https://evilyoutube.com/watch?v=BSTsnWoslP4", search.AudioRef{}, ErrUnsupported},
		{"://bad", search.AudioRef{}, ErrUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got, err := c.Resolve(context.Background(), tt.url)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestStreamURL(t *testing.T) {
	c := fixtureServer(t)
	tests := []struct {
		id, want string
		wantErr  error
	}{
		{"BSTsnWoslP4", "https://redacted.invalid/videoplayback?itag=251", nil},
		{"AACONLY0001", "https://redacted.invalid/videoplayback?itag=140", nil},
		{"CIPHERONL01", "", ErrUnplayable},
		{"LOGINREQ001", "", ErrUnplayable},
		{"NOFIXTURE01", "", ErrUnplayable}, // empty response: no playability status
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			got, err := c.StreamURL(context.Background(), tt.id)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("got %q, %v; want %q, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestHTTPErrorHidesBody(t *testing.T) {
	_, err := fixtureServer(t).StreamURL(context.Background(), "SERVERERR01")
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || strings.Contains(err.Error(), "secret") {
		t.Errorf("err = %v, want HTTP 500 without the body", err)
	}
}

func TestVisitorRefetchedAfterLoginRequired(t *testing.T) {
	c := fixtureServer(t)
	c.visitor = "STALE"
	if _, err := c.StreamURL(context.Background(), "BSTsnWoslP4"); err != nil {
		t.Fatalf("stale visitor id: %v, want one retry with a fresh id", err)
	}
	if c.visitor != "FAKEVISITOR" {
		t.Errorf("visitor = %q, want a fresh one from visitor_id", c.visitor)
	}
	// A video that needs sign-in fails after one retry, with or without a cached id.
	if _, err := c.StreamURL(context.Background(), "LOGINREQ001"); !errors.Is(err, ErrUnplayable) {
		t.Errorf("cached id: err = %v", err)
	}
	if _, err := c.StreamURL(context.Background(), "LOGINREQ001"); !errors.Is(err, ErrUnplayable) {
		t.Errorf("fresh id: err = %v", err)
	}
}

func TestParseClock(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"3:45": 3*time.Minute + 45*time.Second, "1:02:03": time.Hour + 2*time.Minute + 3*time.Second,
		"0:07": 7 * time.Second, "": 0, "45": 0, "LIVE": 0, "1:x": 0, "1:2:3:4": 0, "-1:00": 0,
	} {
		if got := parseClock(in); got != want {
			t.Errorf("parseClock(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCollect(t *testing.T) {
	body := []byte(`{"a":{"k":1,"x":[{"k":{"k":2}},"k",{"y":"k"}]},"k":[3]}`)
	got, err := collect(body, "k")
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, r := range got {
		s = append(s, string(r))
	}
	if want := `1 {"k":2} [3]`; strings.Join(s, " ") != want {
		t.Errorf("collect = %v, want %s", s, want)
	}
	if _, err := collect([]byte(`{"k":`), "k"); err == nil {
		t.Error("truncated JSON: want an error")
	}
}
