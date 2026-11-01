package audio

import (
	"context"
	"errors"
	"testing"
	"time"
)

const fixtures = "../../testdata/search/fixtures"

func TestFakeSearchLists(t *testing.T) {
	f := &FakeSearch{Dir: fixtures}
	ctx := context.Background()
	q := "Daft Punk Harder Better Faster Stronger"

	songs, err := f.SearchSongs(ctx, q, 0)
	if err != nil || len(songs) != 2 {
		t.Fatalf("SearchSongs = %v, %v; want 2 refs", songs, err)
	}
	if songs[0].URL != "https://music.youtube.com/watch?v=hbfsSong001" || songs[0].Duration != 224*time.Second {
		t.Errorf("first song = %+v", songs[0])
	}

	videos, err := f.SearchVideos(ctx, q, 1)
	if err != nil || len(videos) != 1 {
		t.Fatalf("SearchVideos limit 1 = %v, %v", videos, err)
	}
	if videos[0].Duration != 226500*time.Millisecond {
		t.Errorf("fractional duration = %v", videos[0].Duration)
	}

	if got, err := f.SearchSongs(ctx, "no such song", 5); err != nil || len(got) != 0 {
		t.Errorf("unknown query = %v, %v; want empty", got, err)
	}
}

func TestFakeSearchResolve(t *testing.T) {
	f := &FakeSearch{Dir: fixtures}
	ref, err := f.Resolve(context.Background(), "https://music.youtube.com/watch?v=hbfsSong001")
	if err != nil || ref.Title != "Harder, Better, Faster, Stronger" {
		t.Fatalf("Resolve = %+v, %v", ref, err)
	}
	if _, err := f.Resolve(context.Background(), "https://example.com/nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown URL err = %v, want ErrNotFound", err)
	}
}

func TestFakeSearchError(t *testing.T) {
	boom := errors.New("yt-dlp failed")
	f := &FakeSearch{Dir: fixtures, Err: boom}
	ctx := context.Background()
	if _, err := f.SearchSongs(ctx, "x", 1); err != boom {
		t.Errorf("SearchSongs err = %v", err)
	}
	if _, err := f.SearchVideos(ctx, "x", 1); err != boom {
		t.Errorf("SearchVideos err = %v", err)
	}
	if _, err := f.Resolve(ctx, "x"); err != boom {
		t.Errorf("Resolve err = %v", err)
	}
}
