package deezer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const fixtures = "../../../testdata/search/fixtures"

// fakeDir writes searchBody as the fixture for "Daft Punk - Harder, Better, Faster, Stronger",
// so these tests don't depend on recorded data that -record refreshes.
func fakeDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deezer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deezer", "daft-punk-harder-better-faster-stronger.json"), []byte(searchBody), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFakeSearch(t *testing.T) {
	f := &Fake{Dir: fakeDir(t)}
	ctx := context.Background()

	got, err := f.Search(ctx, "Daft Punk - Harder, Better, Faster, Stronger", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d tracks, want 2", len(got))
	}
	studio := got[0]
	if studio.ID != "3135556" || studio.Artist != "Daft Punk" || studio.Album != "Discovery" || studio.Cover != "https://cdn/discovery.jpg" ||
		studio.Duration != 224*time.Second || studio.Rank != 912345 {
		t.Errorf("first track = %+v", studio)
	}

	if got, _ := f.Search(ctx, "daft punk harder better faster stronger", 1); len(got) != 1 {
		t.Errorf("limit 1: got %d tracks", len(got))
	}
	if got, err := f.Search(ctx, "no such song", 10); err != nil || len(got) != 0 {
		t.Errorf("unknown query: got %v, %v; want empty, nil", got, err)
	}
}

func TestFakeTrack(t *testing.T) {
	f := &Fake{Dir: fakeDir(t)}
	tr, err := f.Track(context.Background(), "3135990")
	if err != nil || tr.Album != "Alive 2007" {
		t.Fatalf("Track = %+v, %v", tr, err)
	}
	if _, err := f.Track(context.Background(), "1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
}

func TestFakeErrors(t *testing.T) {
	boom := errors.New("deezer down")
	f := &Fake{Dir: fixtures, Err: boom}
	if _, err := f.Search(context.Background(), "daft punk harder better faster stronger", 0); err != boom {
		t.Errorf("Search err = %v, want injected", err)
	}
	if _, err := f.Track(context.Background(), "3135556"); err != boom {
		t.Errorf("Track err = %v, want injected", err)
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deezer"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "deezer", "bad.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Fake{Dir: dir}).Search(context.Background(), "bad", 0); err == nil {
		t.Error("malformed fixture: want error")
	}
}

func TestFakeArtistTop(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "deezer", "artist"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"data":[{"id":71955234,"title":"Mr. Brightside","duration":222,"rank":711026,"artist":{"name":"The Killers"}},
		{"id":71955236,"title":"Somebody Told Me","duration":197,"rank":601523,"artist":{"name":"The Killers"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "deezer", "artist", "the-killers.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &Fake{Dir: dir}
	got, err := f.ArtistTop(context.Background(), "The Killers", 1)
	if err != nil || len(got) != 1 || got[0].Title != "Mr. Brightside" {
		t.Errorf("got %+v, %v; want Mr. Brightside only", got, err)
	}
	if got, err := f.ArtistTop(context.Background(), "nobody", 5); err != nil || len(got) != 0 {
		t.Errorf("unknown artist: got %v, %v", got, err)
	}
}
