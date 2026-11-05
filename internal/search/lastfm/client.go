package lastfm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/ogredforman/Orpheus/internal/search"
)

const (
	defaultBaseURL = "https://ws.audioscrobbler.com/2.0/"
	maxBody        = 64 << 10 // a track.getInfo response is a few KB, a track.search page ~10 KB
	codeNotFound   = 6        // Last.fm "invalid parameters", returned for an unknown track
)

// builtinKey is the maintainer key used when ORPHEUS_LASTFM_KEY is unset (SPEC §8 Setup [M]).
// shortcut: empty, so without a user key Listeners returns 0 and search runs on Deezer alone; set it once a maintainer key exists.
const builtinKey = ""

// Client is the real search.Popularity on Last.fm track.getInfo and track.search.
// The zero value is ready to use; timeouts come from the caller's context.
type Client struct {
	HTTP    *http.Client // nil means http.DefaultClient
	BaseURL string       // empty means https://ws.audioscrobbler.com/2.0/; tests point it at httptest
	Key     string       // ORPHEUS_LASTFM_KEY; empty means the built-in key
}

var _ search.Popularity = (*Client)(nil)

// Listeners returns Last.fm's listener count for the track; an unknown track has 0. It asks for
// the exact name first and autocorrects only when that finds nothing: autocorrect can move a
// popular page to a near-empty one ("Jason Derulo" → "Jason Derülo": 533k → 11k listeners).
func (c *Client) Listeners(ctx context.Context, artist, title string) (int64, error) {
	var n int64
	for _, autocorrect := range []string{"0", "1"} {
		var info trackInfoResponse
		ok, err := c.call(ctx, url.Values{
			"method": {"track.getInfo"}, "artist": {artist}, "track": {title}, "autocorrect": {autocorrect},
		}, &info)
		if err != nil {
			return 0, err
		}
		if ok {
			if n, err = info.listeners(artist); err != nil || n > 0 {
				return n, err
			}
		}
	}
	return n, nil
}

// TrackArtists returns the artists of up to limit track.search results for query, most
// listeners first.
func (c *Client) TrackArtists(ctx context.Context, query string, limit int) ([]string, error) {
	var resp trackSearchResponse
	ok, err := c.call(ctx, url.Values{
		"method": {"track.search"}, "track": {query}, "limit": {strconv.Itoa(limit)},
	}, &resp)
	if err != nil || !ok {
		return nil, err
	}
	return resp.artists(limit), nil
}

// call runs one API method and decodes the body into out. ok is false when there is no key
// or Last.fm doesn't know the item. Errors never contain the key.
func (c *Client) call(ctx context.Context, v url.Values, out any) (ok bool, err error) {
	method := v.Get("method")
	key := c.Key
	if key == "" {
		key = builtinKey
	}
	if key == "" {
		return false, nil
	}
	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	v.Set("api_key", key)
	v.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+v.Encode(), nil)
	if err != nil {
		return false, fmt.Errorf("lastfm %s: %w", method, stripURL(err))
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false, fmt.Errorf("lastfm %s: %w", method, stripURL(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return false, fmt.Errorf("lastfm %s: %w", method, err)
	}
	if len(body) > maxBody {
		return false, fmt.Errorf("lastfm %s: response larger than %d bytes", method, maxBody)
	}
	// Last.fm sends error objects with 4xx/5xx statuses too, so check the body first.
	var e struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != 0 {
		if e.Error == codeNotFound {
			return false, nil
		}
		return false, fmt.Errorf("lastfm %s: error %d: %s", method, e.Error, e.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("lastfm %s: HTTP %s", method, resp.Status)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return false, fmt.Errorf("lastfm %s: parse response: %w", method, err)
	}
	return true, nil
}

// trackSearchResponse is the Last.fm track.search response (listeners is a string there).
type trackSearchResponse struct {
	Results struct {
		Matches struct {
			Track []searchMatch `json:"track"`
		} `json:"trackmatches"`
	} `json:"results"`
}

type searchMatch struct {
	Artist    string `json:"artist"`
	Listeners string `json:"listeners"`
}

// artists returns up to limit distinct artists, most listeners first.
func (r trackSearchResponse) artists(limit int) []string {
	tracks := slices.Clone(r.Results.Matches.Track)
	n := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	slices.SortStableFunc(tracks, func(a, b searchMatch) int { return cmp.Compare(n(b.Listeners), n(a.Listeners)) })
	var out []string
	for _, t := range tracks {
		if len(out) == limit {
			break
		}
		if t.Artist != "" && !slices.Contains(out, t.Artist) {
			out = append(out, t.Artist)
		}
	}
	return out
}

// stripURL drops the request URL, which carries the API key, from net/http errors.
func stripURL(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}
