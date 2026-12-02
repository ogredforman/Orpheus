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
	"github.com/ogredforman/Orpheus/internal/config"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
	"github.com/ogredforman/Orpheus/internal/setup"
	"github.com/ogredforman/Orpheus/internal/youtube"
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
		return errors.New(`usage: orpheus search [-fake] [-fixtures dir] "<song name or link>" (flags go before the query)`)
	}
	if !*fake {
		s, err := realSearcher(ctx)
		if err != nil {
			return err
		}
		return searchAndPrint(ctx, s, query, w)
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
	return searchAndPrint(ctx, s, query, w)
}

// realSearcher wires the live services: settings from orpheus.env and the
// environment (no token needed), tools from PATH or the tools dir.
func realSearcher(ctx context.Context) (*search.Searcher, error) {
	cfg, err := config.Load("orpheus.env")
	if err != nil {
		return nil, err
	}
	tools, err := (&setup.Installer{Dir: cfg.ToolsDir}).Ensure(ctx)
	if err != nil {
		return nil, fmt.Errorf("tools: %w", err)
	}
	clk := clock.Real()
	route := &audio.Route{Clock: clk}
	route.Check(ctx)
	return &search.Searcher{
		Catalog:    &deezer.Client{},
		Popularity: &lastfm.Client{Key: cfg.LastFMKey.Reveal()},
		Audio:      &search.FallbackAudio{Primary: &youtube.Client{}, Fallback: &audio.YtDlp{Path: tools.YtDlp, Deno: tools.Deno, Route: route}, Clock: clk},
		Clock:      clk,
	}, nil
}

func searchAndPrint(ctx context.Context, s *search.Searcher, query string, w io.Writer) error {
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
		fmt.Fprintln(w, "Chosen: none (no playable audio or no confident pick; the user would be shown the choices)")
		return
	}
	fmt.Fprintf(w, "Chosen: %s - %s\n", track.Artist, track.Title)
	printAudio(w, track.Audio)
}

func printAudio(w io.Writer, a search.AudioRef) {
	fmt.Fprintf(w, "Audio:  %s (%q by %s, %s)\n", a.URL, a.Title, a.Uploader, a.Duration)
}
