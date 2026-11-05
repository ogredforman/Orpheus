package deezer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// searchBody is inline so recording golden fixtures with -record never changes this test.
const searchBody = `{"data":[
{"id":3135556,"title":"Harder, Better, Faster, Stronger","duration":224,"rank":912345,"artist":{"name":"Daft Punk"},"album":{"title":"Discovery","cover_medium":"https://cdn/discovery.jpg"}},
{"id":3135990,"title":"Harder, Better, Faster, Stronger (Live)","duration":341,"rank":401234,"artist":{"name":"Daft Punk"},"album":{"title":"Alive 2007"}}
],"total":2}`

const trackBody = `{"id":3135556,"title":"Harder, Better, Faster, Stronger","duration":224,"rank":912345,
"isrc":"GBDUW0000059","artist":{"name":"Daft Punk"},"album":{"title":"Discovery","cover_medium":"https://cdn/discovery.jpg"}}`

// newServer serves searchBody, track 3135556, and canned failures.
func newServer(t *testing.T) (*Client, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		switch {
		case r.URL.Path == "/search" && r.URL.Query().Get("q") == "daft punk hbfs":
			w.Write([]byte(searchBody))
		case r.URL.Path == "/search" && r.URL.Query().Get("q") == "quota":
			w.Write([]byte(`{"error":{"type":"Exception","message":"Quota limit exceeded","code":4}}`))
		case r.URL.Path == "/search" && r.URL.Query().Get("q") == "broken":
			w.Write([]byte(`{"data":[`))
		case r.URL.Path == "/search" && r.URL.Query().Get("q") == "huge":
			w.Write([]byte(`{"data":"` + strings.Repeat("x", maxBody) + `"}`))
		case r.URL.Path == "/search":
			http.Error(w, "boom", http.StatusInternalServerError)
		case r.URL.Path == "/search/artist":
			w.Write([]byte(`{"data":[{"id":1,"name":"Adèle & Robin","nb_fan":3850},
				{"id":75798,"name":"Adele","nb_fan":15510824},{"id":61817012,"name":"ADELE","nb_fan":497}]}`))
		case r.URL.Path == "/artist/75798/top":
			w.Write([]byte(searchBody))
		case r.URL.Path == "/track/3135556":
			w.Write([]byte(trackBody))
		default:
			w.Write([]byte(`{"error":{"type":"DataException","message":"no data","code":800}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{HTTP: srv.Client(), BaseURL: srv.URL}, &paths
}

func TestClientSearch(t *testing.T) {
	c, paths := newServer(t)
	ctx := context.Background()

	got, err := c.Search(ctx, "daft punk hbfs", 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "3135556" || got[0].Album != "Discovery" || got[0].Cover != "https://cdn/discovery.jpg" || got[0].Duration != 224*time.Second {
		t.Fatalf("Search = %+v", got)
	}
	if want := "/search?limit=25&q=daft+punk+hbfs"; (*paths)[0] != want {
		t.Errorf("request = %s, want %s", (*paths)[0], want)
	}
	if got, err := c.Search(ctx, "daft punk hbfs", 1); err != nil || len(got) != 1 {
		t.Errorf("limit 1: got %d tracks, %v", len(got), err)
	}

	for _, q := range []string{"quota", "broken", "huge", "server error"} {
		if _, err := c.Search(ctx, q, 25); err == nil {
			t.Errorf("Search(%q): want error", q)
		}
	}
	if _, err := c.Search(ctx, "quota", 25); err == nil || !strings.Contains(err.Error(), "Quota limit exceeded") {
		t.Errorf("quota error = %v, want Deezer's message", err)
	}
}

func TestClientTrack(t *testing.T) {
	c, paths := newServer(t)
	ctx := context.Background()

	tr, err := c.Track(ctx, "3135556")
	if err != nil || tr.ISRC != "GBDUW0000059" || tr.Artist != "Daft Punk" || tr.Rank != 912345 {
		t.Fatalf("Track = %+v, %v", tr, err)
	}
	if _, err := c.Track(ctx, "1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
	n := len(*paths)
	for _, id := range []string{"", "../search", "12a", "-5"} {
		if _, err := c.Track(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Track(%q): err = %v, want ErrNotFound", id, err)
		}
	}
	if len(*paths) != n {
		t.Errorf("invalid ids reached the server: %v", (*paths)[n:])
	}
}

func TestClientContextCanceled(t *testing.T) {
	c, _ := newServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Search(ctx, "daft punk hbfs", 25); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestClientArtistTop(t *testing.T) {
	c, paths := newServer(t)
	ctx := context.Background()
	got, err := c.ArtistTop(ctx, "adele", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "3135556" {
		t.Errorf("tracks = %+v, want the first top track", got)
	}
	// The exact name match with the most fans, not the first or a partial match.
	if want := "/artist/75798/top?limit=1"; (*paths)[1] != want {
		t.Errorf("top request = %q, want %q", (*paths)[1], want)
	}
	got, err = c.ArtistTop(ctx, "Nobody Here", 10)
	if err != nil || len(got) != 0 {
		t.Errorf("unknown artist: got %v, %v; want none, nil", got, err)
	}
}
