package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/store"
)

func TestHistoryValue(t *testing.T) {
	tests := []struct {
		e    store.HistoryEntry
		want string
	}{
		{store.HistoryEntry{CatalogID: "3135556", SourceURL: "https://yt/a"}, "dz:3135556"},
		{store.HistoryEntry{SourceURL: "https://yt/a"}, "https://yt/a"},
	}
	for _, tt := range tests {
		if got := historyValue(tt.e); got != tt.want {
			t.Errorf("historyValue(%+v) = %q, want %q", tt.e, got, tt.want)
		}
	}
}

func historyMenu(m discord.MessageUpdate) []discord.StringSelectMenuOption {
	comps := *m.Components
	if len(comps) < 2 {
		return nil
	}
	return comps[1].(discord.ActionRowComponent).Components[0].(discord.StringSelectMenuComponent).Options
}

func TestShowHistory(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	db := h.p.workers.deps.Store
	if res := h.p.showHistory(ctx, guild, 1); !strings.Contains(*res.msg.Content, "Nothing has been played") {
		t.Errorf("empty history: %q", *res.msg.Content)
	}
	at := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for i := 1; i <= 12; i++ {
		e := store.HistoryEntry{GuildID: guild, Title: fmt.Sprintf("Song %d", i), Artist: "A", SourceURL: fmt.Sprintf("https://yt/%d", i), RequestedBy: alice, PlayedAt: at}
		switch i {
		case 12: // newest; same song as 11, offered once
			e.SourceURL = "https://yt/11"
		case 10:
			e.SourceURL = "https://yt/" + strings.Repeat("x", 100)
		}
		if err := db.AddHistory(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		page       int
		want       []string
		notWant    []string
		prev, next bool // disabled
		values     []string
	}{
		{1, []string{"**1.** Song 12 — A · <@100> · <t:", "**10.** Song 3 "}, []string{"**11.**"}, true, false,
			[]string{"https://yt/11", "https://yt/9", "https://yt/8", "https://yt/7", "https://yt/6", "https://yt/5", "https://yt/4", "https://yt/3"}},
		{2, []string{"**11.** Song 2 ", "**12.** Song 1 "}, []string{"**10.**"}, false, true, []string{"https://yt/2", "https://yt/1"}},
		{5, []string{"**1.** Song 12 "}, nil, true, false, nil}, // past the end: first page
	}
	for _, tt := range tests {
		res := h.p.showHistory(ctx, guild, tt.page)
		if res.ephemeral {
			t.Fatalf("page %d: %q", tt.page, *res.msg.Content)
		}
		d := (*res.msg.Embeds)[0].Description
		for _, w := range tt.want {
			if !strings.Contains(d, w) {
				t.Errorf("page %d lacks %q:\n%s", tt.page, w, d)
			}
		}
		for _, w := range tt.notWant {
			if strings.Contains(d, w) {
				t.Errorf("page %d has %q:\n%s", tt.page, w, d)
			}
		}
		row := (*res.msg.Components)[0].(discord.ActionRowComponent).Components
		if prev, next := row[0].(discord.ButtonComponent), row[1].(discord.ButtonComponent); prev.Disabled != tt.prev || next.Disabled != tt.next {
			t.Errorf("page %d: buttons disabled = %v/%v, want %v/%v", tt.page, prev.Disabled, next.Disabled, tt.prev, tt.next)
		}
		if tt.values == nil {
			continue
		}
		var got []string
		for _, o := range historyMenu(res.msg) {
			got = append(got, o.Value)
		}
		if fmt.Sprint(got) != fmt.Sprint(tt.values) {
			t.Errorf("page %d menu values = %v, want %v", tt.page, got, tt.values)
		}
	}
}

func TestHistoryRequeue(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	h.p.play(ctx, req(alice), hbfs)
	if err := h.p.workers.get(guild).Skip(ctx); err != nil { // writes the history entry
		t.Fatal(err)
	}
	opts := historyMenu(h.p.showHistory(ctx, guild, 1).msg)
	if len(opts) != 1 || !strings.HasPrefix(opts[0].Value, "dz:") {
		t.Fatalf("menu = %+v, want one dz: option", opts)
	}
	res := h.p.play(ctx, req(bob), opts[0].Value)
	if res.ephemeral || !strings.Contains((*res.msg.Embeds)[0].Title, "Harder") {
		t.Errorf("re-queue reply = %+v", res.msg)
	}
}

func TestSetTimeouts(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	for _, bad := range [][2]int{{0, 5}, {5, 0}, {121, 5}, {5, 121}} {
		if res := h.p.setTimeouts(ctx, guild, bad[0], bad[1]); !res.ephemeral {
			t.Errorf("setTimeouts(%v) accepted", bad)
		}
	}
	res := h.p.setTimeouts(ctx, guild, 1, 10)
	if res.ephemeral || !strings.Contains(*res.msg.Content, "after 1 minute with nobody") || !strings.Contains(*res.msg.Content, "after 10 minutes with nothing") {
		t.Errorf("reply = %q", *res.msg.Content)
	}
	s, err := h.p.workers.deps.Store.GuildSettings(ctx, guild)
	if err != nil || s.AloneTimeout != time.Minute || s.IdleTimeout != 10*time.Minute {
		t.Errorf("settings = %+v, %v", s, err)
	}
}

// failingRead is a Store whose settings read fails.
type failingRead struct{ player.Store }

func (failingRead) GuildSettings(context.Context, snowflake.ID) (store.GuildSettings, error) {
	return store.GuildSettings{}, fmt.Errorf("disk gone")
}

func TestSetTimeoutsReadFails(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	h.p.workers.deps.Store = failingRead{h.p.workers.deps.Store}
	if res := h.p.setTimeouts(context.Background(), guild, 1, 10); !res.ephemeral {
		t.Errorf("reply = %+v, want ephemeral error", res.msg)
	}
}
