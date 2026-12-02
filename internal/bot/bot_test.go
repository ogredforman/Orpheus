package bot

import (
	"context"
	"net/url"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
)

func TestInviteURL(t *testing.T) {
	u, err := url.Parse(inviteURL(1234))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	// View Channel, Send Messages, Embed Links, Connect, Speak.
	want := map[string]string{"client_id": "1234", "scope": "bot applications.commands", "permissions": "3165184"}
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if u.Host != "discord.com" || u.Path != "/oauth2/authorize" {
		t.Errorf("url = %s", u)
	}
}

func TestWorkersOnePerGuild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ws := &workers{ctx: ctx}

	var wg sync.WaitGroup
	got := make([][2]any, 20)
	for i := range got {
		wg.Go(func() { got[i] = [2]any{ws.get(1), ws.get(2)} })
	}
	wg.Wait()
	for _, g := range got {
		if g[0] != got[0][0] || g[1] != got[0][1] {
			t.Fatal("a guild got more than one worker")
		}
	}
	if got[0][0] == got[0][1] {
		t.Fatal("two guilds share a worker")
	}

	cancel()
	done := make(chan struct{})
	go func() { ws.wait(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("workers did not stop after cancel")
	}
}

func TestWaitGivesUpAtDeadline(t *testing.T) {
	wctx, stop := context.WithCancel(context.Background()) // not cancelled until cleanup: the worker keeps running
	t.Cleanup(stop)
	ws := &workers{ctx: wctx}
	ws.get(snowflake.ID(1))
	fc := clock.NewFake(time.Unix(0, 0))
	ctx, cancel := deadline(context.Background(), fc, shutdownTimeout)
	defer cancel()

	done := make(chan struct{})
	go func() { ws.wait(ctx); close(done) }()
	fc.Advance(shutdownTimeout - time.Millisecond)
	select {
	case <-done:
		t.Fatal("wait returned before the deadline")
	case <-time.After(20 * time.Millisecond):
	}
	fc.Advance(time.Millisecond)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("wait ignored the deadline")
	}
}

func TestCommandNames(t *testing.T) {
	var names []string
	for _, c := range commands {
		names = append(names, c.CommandName())
	}
	want := []string{"play", "pause", "resume", "skip", "stop", "queue", "shuffle", "loop", "history", "settings"}
	if !slices.Equal(names, want) {
		t.Fatalf("commands = %v, want %v", names, want)
	}
}
