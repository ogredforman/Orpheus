package bot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/store"
)

const (
	permGuild = snowflake.ID(1) // also the @everyone role
	dj        = snowflake.ID(10)
	mod       = snowflake.ID(11)
	muted     = snowflake.ID(12)
)

func rule(command string, kind store.RuleKind, target snowflake.ID) store.PermissionRule {
	return store.PermissionRule{GuildID: permGuild, Command: command, Kind: kind, TargetID: target}
}

func TestPermits(t *testing.T) {
	tests := []struct {
		name    string
		rules   []store.PermissionRule
		command string
		user    snowflake.ID
		roles   []snowflake.ID
		want    bool
	}{
		{"no rules", nil, "skip", alice, nil, true},
		{"user denied on the command", []store.PermissionRule{rule("skip", store.DenyUser, alice)}, "skip", alice, nil, false},
		{"another user denied", []store.PermissionRule{rule("skip", store.DenyUser, bob)}, "skip", alice, nil, true},
		{"user denied on the group", []store.PermissionRule{rule("controls", store.DenyUser, alice)}, "stop", alice, nil, false},
		{"group rule skips other commands", []store.PermissionRule{rule("controls", store.DenyUser, alice)}, "play", alice, nil, true},
		{"user denied on all", []store.PermissionRule{rule("all", store.DenyUser, alice)}, "history", alice, nil, false},
		{"role denied", []store.PermissionRule{rule("play", store.DenyRole, muted)}, "play", alice, []snowflake.ID{muted}, false},
		{"@everyone denied", []store.PermissionRule{rule("all", store.DenyRole, permGuild)}, "queue", alice, []snowflake.ID{permGuild}, false},
		{"allow-list, has role", []store.PermissionRule{rule("controls", store.AllowRole, dj)}, "skip", alice, []snowflake.ID{dj}, true},
		{"allow-list, lacks role", []store.PermissionRule{rule("controls", store.AllowRole, dj)}, "skip", alice, nil, false},
		{"deny beats allow", []store.PermissionRule{rule("skip", store.AllowRole, dj), rule("skip", store.DenyRole, muted)}, "skip", alice, []snowflake.ID{dj, muted}, false},
		{"user deny beats allowed role", []store.PermissionRule{rule("all", store.AllowRole, dj), rule("skip", store.DenyUser, alice)}, "skip", alice, []snowflake.ID{dj}, false},
		{"command allow-list overrides the group's", []store.PermissionRule{rule("controls", store.AllowRole, dj), rule("skip", store.AllowRole, mod)}, "skip", alice, []snowflake.ID{mod}, true},
		{"command allow-list overrides the group's, other way", []store.PermissionRule{rule("controls", store.AllowRole, dj), rule("skip", store.AllowRole, mod)}, "skip", alice, []snowflake.ID{dj}, false},
		{"group allow-list overrides all's", []store.PermissionRule{rule("all", store.AllowRole, dj), rule("controls", store.AllowRole, mod)}, "pause", alice, []snowflake.ID{mod}, true},
		{"all allow-list applies", []store.PermissionRule{rule("all", store.AllowRole, dj)}, "history", alice, nil, false},
		{"allow @everyone", []store.PermissionRule{rule("play", store.AllowRole, permGuild)}, "play", alice, []snowflake.ID{permGuild}, true},
		{"several allowed roles", []store.PermissionRule{rule("play", store.AllowRole, dj), rule("play", store.AllowRole, mod)}, "play", alice, []snowflake.ID{mod}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := permits(tt.rules, tt.command, tt.user, tt.roles); got != tt.want {
				t.Errorf("permits = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestComponentCommand(t *testing.T) {
	for id, want := range map[string]string{
		npPrefix + "skip":     "skip",
		npPrefix + "pause":    "pause",
		pickPrefix + "3":      "play",
		altPrefix + "7":       "play",
		altPickPrefix + "7:9": "play",
		historyPickID:         "play",
		queuePrefix + "2":     "",
		historyPrefix + "2":   "",
	} {
		if got := componentCommand(id); got != want {
			t.Errorf("componentCommand(%q) = %q, want %q", id, got, want)
		}
	}
}

type fakeRules struct {
	rules []store.PermissionRule
	err   error
}

func (f fakeRules) Rules(context.Context, snowflake.ID) ([]store.PermissionRule, error) {
	return f.rules, f.err
}

func TestGate(t *testing.T) {
	g := permGuild
	member := func(perms discord.Permissions, roles ...snowflake.ID) *discord.ResolvedMember {
		return &discord.ResolvedMember{Member: discord.Member{User: discord.User{ID: alice}, RoleIDs: roles}, Permissions: perms}
	}
	denyAlice := fakeRules{rules: []store.PermissionRule{rule("all", store.DenyUser, alice)}}
	tests := []struct {
		name    string
		rules   RuleStore
		guild   *snowflake.ID
		m       *discord.ResolvedMember
		command string
		want    string // "" = allowed; else a word the private reply contains
	}{
		{"settings, member", nil, &g, member(0), "settings", "admins"},
		{"settings, manage server", nil, &g, member(discord.PermissionManageGuild), "settings", ""},
		{"settings, administrator", nil, &g, member(discord.PermissionAdministrator), "settings", ""},
		{"denied by a rule", denyAlice, &g, member(0), "skip", "/skip"},
		{"admins ignore rules", denyAlice, &g, member(discord.PermissionManageGuild), "skip", ""},
		{"paging is never gated", denyAlice, &g, member(0), "", ""},
		{"no rule store", nil, &g, member(0), "skip", ""},
		{"rules unreadable", fakeRules{err: errors.New("disk")}, &g, member(0), "skip", ""},
		{"roles come from the member", fakeRules{rules: []store.PermissionRule{rule("play", store.AllowRole, dj)}}, &g, member(0, dj), "play", ""},
		{"@everyone is every member's role", fakeRules{rules: []store.PermissionRule{rule("play", store.DenyRole, permGuild)}}, &g, member(0, dj), "play", "/play"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &plays{rules: tt.rules, clock: clock.NewFake(time.Unix(0, 0)), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			var got []discord.MessageCreate
			ok := p.gate(context.Background(), tt.guild, tt.m, tt.command, func(m discord.MessageCreate) error {
				got = append(got, m)
				return nil
			})
			if ok != (tt.want == "") {
				t.Fatalf("gate = %v, want allowed=%v", ok, tt.want == "")
			}
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("allowed but answered %v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Flags&discord.MessageFlagEphemeral == 0 || len(got[0].Embeds) == 0 || !strings.Contains(got[0].Embeds[0].Description, tt.want) {
				t.Fatalf("reply = %+v, want one ephemeral reply mentioning %q", got, tt.want)
			}
		})
	}
}

// stuckRules is a wedged database: it signals the call started, then blocks until ctx ends.
type stuckRules struct{ started chan struct{} }

func (s stuckRules) Rules(ctx context.Context, _ snowflake.ID) ([]store.PermissionRule, error) {
	close(s.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestGateRulesTimeout(t *testing.T) {
	g := permGuild
	clk := clock.NewFake(time.Unix(0, 0))
	rules := stuckRules{started: make(chan struct{})}
	p := &plays{rules: rules, clock: clk, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	m := &discord.ResolvedMember{Member: discord.Member{User: discord.User{ID: 100}}}
	done := make(chan bool)
	go func() {
		done <- p.gate(context.Background(), &g, m, "skip", func(discord.MessageCreate) error {
			t.Error("answered while allowing")
			return nil
		})
	}()
	<-rules.started
	clk.Advance(rulesTimeout)
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("gate refused when the rules lookup timed out")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gate still blocked after the deadline")
	}
}
