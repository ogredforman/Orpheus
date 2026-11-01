package deezer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ogredforman/Orpheus/internal/search"
)

const (
	defaultBaseURL = "https://api.deezer.com"
	maxBody        = 1 << 20 // a 25-track search response is ~20 KB
	codeNoData     = 800     // Deezer's "no data" error code, e.g. an unknown track id
)

// Client is the real search.Catalog on the public Deezer API (no key needed).
// The zero value is ready to use; timeouts come from the caller's context.
type Client struct {
	HTTP    *http.Client // nil means http.DefaultClient
	BaseURL string       // empty means https://api.deezer.com; tests point it at httptest
}

var _ search.Catalog = (*Client)(nil)

// errorJSON is the error object Deezer returns, usually with HTTP 200.
type errorJSON struct {
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Code    int    `json:"code"`
	} `json:"error"`
}

// Search returns up to limit tracks (Deezer's default page when limit <= 0).
func (c *Client) Search(ctx context.Context, query string, limit int) ([]search.CatalogTrack, error) {
	v := url.Values{"q": {query}}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	var resp searchResponse
	if err := c.get(ctx, "/search?"+v.Encode(), &resp); err != nil {
		return nil, fmt.Errorf("deezer search: %w", err)
	}
	out := make([]search.CatalogTrack, 0, len(resp.Data))
	for _, t := range resp.Data {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, t.catalogTrack())
	}
	return out, nil
}

// Track looks up one track by its numeric Deezer id; an unknown id returns ErrNotFound.
func (c *Client) Track(ctx context.Context, id string) (search.CatalogTrack, error) {
	// The id can come from a user-controlled interaction value, so only digits reach the URL.
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return search.CatalogTrack{}, fmt.Errorf("deezer track %q: invalid id: %w", id, ErrNotFound)
	}
	var t trackJSON
	if err := c.get(ctx, "/track/"+id, &t); err != nil {
		return search.CatalogTrack{}, fmt.Errorf("deezer track %s: %w", id, err)
	}
	return t.catalogTrack(), nil
}

// get fetches path and decodes the JSON body into out, turning Deezer error objects into errors.
func (c *Client) get(ctx context.Context, path string, out any) error {
	base := c.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxBody {
		return fmt.Errorf("response larger than %d bytes", maxBody)
	}
	var e errorJSON
	if err := json.Unmarshal(body, &e); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	if e.Error != nil {
		if e.Error.Code == codeNoData {
			return ErrNotFound
		}
		return fmt.Errorf("%s (code %d): %s", e.Error.Type, e.Error.Code, e.Error.Message)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("parse response: %w", err)
	}
	return nil
}
