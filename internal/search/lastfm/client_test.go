package lastfm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

const testKey = "test-key-123"

// newServer answers track.getInfo by track name with canned Last.fm bodies and records each query.
func newServer(t *testing.T) (*Client, *[]url.Values) {
	t.Helper()
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		queries = append(queries, q)
		if q.Get("method") == "track.search" {
			w.Write([]byte(`{"results":{"trackmatches":{"track":[
				{"name":"Mr Brightside","artist":"McFly","listeners":"10351"},
				{"name":"Mr Brightside","artist":"The Killers","listeners":"519321"},
				{"name":"Mr. Brightside","artist":"The Killers","listeners":"2000"},
				{"name":"Mr Brightside","artist":"Killers","listeners":"8230"}]}}}`))
			return
		}
		switch q.Get("track") {
		case "Harder, Better, Faster, Stronger":
			w.Write([]byte(`{"track":{"name":"Harder, Better, Faster, Stronger","listeners":"1834567","playcount":"12000000"}}`))
		case "autocorrected":
			w.Write([]byte(`{"track":{"name":"Stairway to Heaven","listeners":"1488762","artist":{"name":"Led Zeppelin"}}}`))
		case "renamed": // autocorrect moves the artist to a near-empty page
			if q.Get("autocorrect") == "1" {
				w.Write([]byte(`{"track":{"name":"renamed","listeners":"14661","artist":{"name":"Däft Punk"}}}`))
			} else {
				w.Write([]byte(`{"track":{"name":"renamed","listeners":"387978","artist":{"name":"Daft Punk"}}}`))
			}
		case "typo": // only the autocorrected name is known
			if q.Get("autocorrect") == "1" {
				w.Write([]byte(`{"track":{"name":"typo","listeners":"77","artist":{"name":"Daft Punk"}}}`))
			} else {
				w.Write([]byte(`{"error":6,"message":"Track not found","links":[]}`))
			}
		case "same artist":
			w.Write([]byte(`{"track":{"name":"same artist","listeners":"42","artist":{"name":"Daft Punk"}}}`))
		case "missing":
			w.Write([]byte(`{"error":6,"message":"Track not found","links":[]}`))
		case "badkey":
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"error":10,"message":"Invalid API key - You must be granted a valid key by last.fm"}`))
		case "notanumber":
			w.Write([]byte(`{"track":{"listeners":"lots"}}`))
		case "broken":
			w.Write([]byte(`{"track":`))
		case "huge":
			w.Write([]byte(`{"track":{"listeners":"1","x":"` + strings.Repeat("x", maxBody) + `"}}`))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/2.0/", Key: testKey}, &queries
}

func TestListeners(t *testing.T) {
	tests := []struct {
		track   string
		want    int64
		wantErr string
	}{
		{"Harder, Better, Faster, Stronger", 1834567, ""},
		{"missing", 0, ""},
		{"autocorrected", 0, ""}, // answered for another artist
		{"same artist", 42, ""},
		{"renamed", 387978, ""}, // exact name wins over autocorrect
		{"typo", 77, ""},        // autocorrect only when the exact name is unknown
		{"badkey", 0, "error 10"},
		{"notanumber", 0, "parse listeners"},
		{"broken", 0, "parse response"},
		{"huge", 0, "larger than"},
		{"server error", 0, "HTTP 500"},
	}
	for _, tt := range tests {
		t.Run(tt.track, func(t *testing.T) {
			c, _ := newServer(t)
			got, err := c.Listeners(context.Background(), "Daft Punk", tt.track)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("listeners = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestListenersQuery(t *testing.T) {
	c, queries := newServer(t)
	if _, err := c.Listeners(context.Background(), "Daft Punk", "Harder, Better, Faster, Stronger"); err != nil {
		t.Fatal(err)
	}
	if len(*queries) != 1 {
		t.Fatalf("%d requests, want 1: an exact-name hit needs no autocorrect retry", len(*queries))
	}
	q := (*queries)[0]
	want := map[string]string{
		"method": "track.getInfo", "artist": "Daft Punk", "track": "Harder, Better, Faster, Stronger",
		"api_key": testKey, "format": "json", "autocorrect": "0",
	}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
}

func TestListenersBuiltinKey(t *testing.T) {
	c, queries := newServer(t)
	c.Key = ""
	n, err := c.Listeners(context.Background(), "Daft Punk", "Harder, Better, Faster, Stronger")
	if builtinKey == "" {
		// No built-in key yet: no request, 0 listeners, no error.
		if err != nil || n != 0 || len(*queries) != 0 {
			t.Fatalf("got %d, %v, %d requests; want 0, nil, none", n, err, len(*queries))
		}
		return
	}
	if err != nil || (*queries)[0].Get("api_key") != builtinKey {
		t.Fatalf("err = %v, api_key = %q", err, (*queries)[0].Get("api_key"))
	}
}

func TestListenersErrorHidesKey(t *testing.T) {
	c := &Client{BaseURL: "http://127.0.0.1:1/2.0/", Key: testKey} // nothing listens on port 1
	_, err := c.Listeners(context.Background(), "Daft Punk", "x")
	if err == nil {
		t.Fatal("want a connection error")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("error leaks the key: %v", err)
	}
}

func TestTrackArtists(t *testing.T) {
	c, queries := newServer(t)
	got, err := c.TrackArtists(context.Background(), "mr brightside", 2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"The Killers", "McFly"}; !slices.Equal(got, want) {
		t.Errorf("artists = %q, want %q (most listeners first, distinct, limited)", got, want)
	}
	q := (*queries)[0]
	if q.Get("method") != "track.search" || q.Get("track") != "mr brightside" || q.Get("limit") != "2" || q.Get("api_key") != testKey {
		t.Errorf("query = %v", q)
	}
}

func TestListenersAutocorrectRetry(t *testing.T) {
	c, queries := newServer(t)
	if _, err := c.Listeners(context.Background(), "Daft Punk", "typo"); err != nil {
		t.Fatal(err)
	}
	if len(*queries) != 2 {
		t.Fatalf("%d requests, want 2: an unknown exact name retries with autocorrect", len(*queries))
	}
	for i, want := range []string{"0", "1"} {
		if got := (*queries)[i].Get("autocorrect"); got != want {
			t.Errorf("request %d autocorrect = %q, want %q", i, got, want)
		}
	}
}
