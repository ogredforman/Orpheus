package lastfm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ogredforman/Orpheus/internal/search"
)

const (
	defaultBaseURL = "https://ws.audioscrobbler.com/2.0/"
	maxBody        = 64 << 10 // a track.getInfo response is a few KB
	codeNotFound   = 6        // Last.fm "invalid parameters", returned for an unknown track
)

// builtinKey is the maintainer key used when ORPHEUS_LASTFM_KEY is unset (SPEC §8 Setup [M]).
// shortcut: empty, so without a user key Listeners returns 0 and search runs on Deezer alone; set it once a maintainer key exists.
const builtinKey = ""

// Client is the real search.Popularity on Last.fm track.getInfo.
// The zero value is ready to use; timeouts come from the caller's context.
type Client struct {
	HTTP    *http.Client // nil means http.DefaultClient
	BaseURL string       // empty means https://ws.audioscrobbler.com/2.0/; tests point it at httptest
	Key     string       // ORPHEUS_LASTFM_KEY; empty means the built-in key
}

var _ search.Popularity = (*Client)(nil)

// Listeners returns Last.fm's listener count for the track; an unknown track has 0.
func (c *Client) Listeners(ctx context.Context, artist, title string) (int64, error) {
	key := c.Key
	if key == "" {
		key = builtinKey
	}
	if key == "" {
		return 0, nil
	}
	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	v := url.Values{
		"method": {"track.getInfo"}, "artist": {artist}, "track": {title},
		"api_key": {key}, "format": {"json"}, "autocorrect": {"1"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+v.Encode(), nil)
	if err != nil {
		return 0, fmt.Errorf("lastfm track.getInfo: %w", stripURL(err))
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("lastfm track.getInfo: %w", stripURL(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return 0, fmt.Errorf("lastfm track.getInfo: %w", err)
	}
	if len(body) > maxBody {
		return 0, fmt.Errorf("lastfm track.getInfo: response larger than %d bytes", maxBody)
	}
	// Last.fm sends error objects with 4xx/5xx statuses too, so check the body first.
	var e struct {
		Error   int    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != 0 {
		if e.Error == codeNotFound {
			return 0, nil
		}
		return 0, fmt.Errorf("lastfm track.getInfo: error %d: %s", e.Error, e.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("lastfm track.getInfo: HTTP %s", resp.Status)
	}
	var info trackInfoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		return 0, fmt.Errorf("lastfm track.getInfo: parse response: %w", err)
	}
	n, err := strconv.ParseInt(info.Track.Listeners, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("lastfm track.getInfo: parse listeners: %w", err)
	}
	return n, nil
}

// stripURL drops the request URL, which carries the API key, from net/http errors.
func stripURL(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}
	return err
}
