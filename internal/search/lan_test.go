package search_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/ogredforman/Orpheus/internal/search"
)

func TestURLLocalNetworkRefused(t *testing.T) {
	lookup := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "router.home":
			return []netip.Addr{netip.MustParseAddr("192.168.1.1")}, nil
		case "split.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.5")}, nil
		case "public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return nil, errors.New("no such host")
	}
	const public = "https://public.example/song"
	dir := writeFixtures(t, map[string]string{
		"ytdlp/resolve/" + search.FixtureKey(public) + ".json": `{"title":"Song","uploader":"Someone","duration":200,"webpage_url":"` + public + `"}`,
	})
	s := newSearcher(dir, nil, nil)
	s.LookupHost = lookup

	for _, u := range []string{
		"http://192.168.1.1/", "http://127.0.0.1:8080/x", "http://[::1]/", "http://169.254.169.254/latest",
		"http://0.0.0.0/", "http://100.100.1.1/", "http://[::ffff:10.0.0.1]/", "http://router.home/", "https://split.example/",
		"https://unknown.example/",
	} {
		if _, _, err := s.Search(context.Background(), u); !errors.Is(err, search.ErrBadURL) {
			t.Errorf("Search(%q) err = %v, want ErrBadURL", u, err)
		}
	}
	track, _, err := s.Search(context.Background(), public)
	if err != nil || track == nil || track.Title != "Song" {
		t.Fatalf("public URL: track %+v, err %v", track, err)
	}
}
