package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
)

// runSearch implements `orpheus search [-fake] [-fixtures dir] <query>` (SPEC §8 Search [P]).
func runSearch(ctx context.Context, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(w)
	fake := fs.Bool("fake", false, "search recorded fixtures instead of the real services")
	fixtures := fs.String("fixtures", "testdata/search/fixtures", "fixtures directory used with -fake")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	query := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(query) == "" {
		return errors.New(`usage: orpheus search -fake [-fixtures dir] "<song name or link>" (flags go before the query)`)
	}
	if !*fake {
		return errors.New("only -fake works for now (flags go before the query); the real music services are connected in a later version")
	}
	// The fakes read a missing file as "no results", so a wrong folder would look like an empty search.
	if _, err := os.Stat(*fixtures); err != nil {
		return fmt.Errorf("fixtures folder: %w", err)
	}

	s := &search.Searcher{
		Catalog:    &deezer.Fake{Dir: *fixtures},
		Popularity: &lastfm.Fake{Dir: *fixtures},
		Audio:      &audio.FakeSearch{Dir: *fixtures},
		Clock:      clock.Real(),
	}
	track, res, err := s.Search(ctx, query)
	if err != nil {
		return err
	}
	printResult(w, track, res)
	return nil
}

func printResult(w io.Writer, track *search.Track, res search.SearchResult) {
	if track != nil && track.Catalog == nil && len(res.Candidates) == 0 {
		fmt.Fprintln(w, "Direct link (no search)")
		printAudio(w, track.Audio)
		return
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "#\tArtist - Title\tText\tPop\tListeners\tPenalty\tTotal\tAudio")
	for i, c := range res.Candidates {
		url := ""
		if c.Audio != nil {
			url = c.Audio.URL
		}
		fmt.Fprintf(tw, "%d\t%s - %s\t%.3f\t%.3f\t%d\t%.3f\t%.3f\t%s\n",
			i+1, c.Track.Artist, c.Track.Title, c.TextScore, c.PopularityScore, c.Listeners, c.VariantPenalty, c.TotalScore, url)
	}
	tw.Flush()

	if res.Confident {
		fmt.Fprintln(w, "Confident: yes")
	} else {
		fmt.Fprintln(w, "Confident: no")
	}
	if track == nil {
		fmt.Fprintln(w, "Chosen: none (no confident pick; the user would be shown the choices)")
		return
	}
	fmt.Fprintf(w, "Chosen: %s - %s\n", track.Artist, track.Title)
	printAudio(w, track.Audio)
}

func printAudio(w io.Writer, a search.AudioRef) {
	fmt.Fprintf(w, "Audio:  %s (%q by %s, %s)\n", a.URL, a.Title, a.Uploader, a.Duration)
}
