package setup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

func TestDiscordValidator(t *testing.T) {
	const token = "MTIz.secret-token"
	tests := []struct {
		name     string
		status   int
		body     string
		wantID   snowflake.ID
		wantName string
		wantErr  error // nil with errSub empty means success
		errSub   string
	}{
		{"ok", 200, `{"id":"123456789012345678","name":"My App","bot":{"username":"Orpheus"}}`, 123456789012345678, "Orpheus", nil, ""},
		{"no bot user falls back to app name", 200, `{"id":"5","name":"My App"}`, 5, "My App", nil, ""},
		{"rejected", 401, `{"message":"401: Unauthorized"}`, 0, "", ErrTokenRejected, ""},
		{"server error", 500, ``, 0, "", nil, "HTTP 500"},
		{"bad json", 200, `not json`, 0, "", nil, "unexpected reply"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/applications/@me" || r.Header.Get("Authorization") != "Bot "+token {
					t.Errorf("request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
				}
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			id, name, err := DiscordValidator{BaseURL: srv.URL}.Validate(context.Background(), token)
			if id != tt.wantID || name != tt.wantName {
				t.Errorf("got %v %q, want %v %q", id, name, tt.wantID, tt.wantName)
			}
			switch {
			case tt.wantErr != nil && !errors.Is(err, tt.wantErr):
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			case tt.errSub != "" && (err == nil || !strings.Contains(err.Error(), tt.errSub)):
				t.Errorf("err = %v, want containing %q", err, tt.errSub)
			case tt.wantErr == nil && tt.errSub == "" && err != nil:
				t.Errorf("err = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "secret-token") {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}
