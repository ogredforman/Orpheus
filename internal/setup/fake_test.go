package setup

import (
	"context"
	"errors"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// fakeValidator accepts exactly one token and returns a fixed app id and name (SPEC §10.4).
type fakeValidator struct {
	token   string
	appID   snowflake.ID
	botName string
}

var _ TokenValidator = fakeValidator{}

var errBadToken = errors.New("fake: token rejected")

func (v fakeValidator) Validate(_ context.Context, token string) (snowflake.ID, string, error) {
	if token != v.token {
		return 0, "", errBadToken
	}
	return v.appID, v.botName, nil
}

// fakeInstaller returns fixed tool paths, or err when set (SPEC §10.4).
type fakeInstaller struct {
	tools Tools
	err   error
}

var _ ToolInstaller = fakeInstaller{}

func (i fakeInstaller) Ensure(context.Context) (Tools, error) {
	if i.err != nil {
		return Tools{}, i.err
	}
	return i.tools, nil
}

func TestFakeValidator(t *testing.T) {
	v := fakeValidator{token: "good", appID: 7, botName: "Orpheus"}
	tests := []struct {
		token   string
		wantID  snowflake.ID
		wantErr error
	}{
		{"good", 7, nil},
		{"bad", 0, errBadToken},
		{"", 0, errBadToken},
	}
	for _, tt := range tests {
		id, _, err := v.Validate(context.Background(), tt.token)
		if id != tt.wantID || err != tt.wantErr {
			t.Errorf("Validate(%q) = %v, %v; want %v, %v", tt.token, id, err, tt.wantID, tt.wantErr)
		}
	}
}

func TestFakeInstaller(t *testing.T) {
	want := Tools{YtDlp: "/t/yt-dlp", FFmpeg: "/t/ffmpeg", Deno: "/t/deno"}
	if got, err := (fakeInstaller{tools: want}).Ensure(context.Background()); err != nil || got != want {
		t.Errorf("Ensure = %+v, %v", got, err)
	}
	boom := errors.New("download failed")
	if _, err := (fakeInstaller{err: boom}).Ensure(context.Background()); err != boom {
		t.Errorf("Ensure err = %v, want injected", err)
	}
}
