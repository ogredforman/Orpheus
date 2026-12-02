package bot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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
		{"old queue rule still limits viewing", []store.PermissionRule{rule("queue", store.AllowRole, dj)}, "queue view", alice, nil, false},
		{"old queue rule still limits changing", []store.PermissionRule{rule("queue", store.AllowRole, dj)}, "queue change", alice, nil, false},
		{"everyone views, DJ changes: view", []store.PermissionRule{rule("queue", store.AllowRole, dj), rule("queue view", store.AllowRole, permGuild)}, "queue view", alice, []snowflake.ID{permGuild}, true},
		{"everyone views, DJ changes: change", []store.PermissionRule{rule("queue", store.AllowRole, dj), rule("queue view", store.AllowRole, permGuild)}, "queue change", alice, []snowflake.ID{permGuild}, false},
		{"queue change rule covers shuffle", []store.PermissionRule{rule("queue change", store.DenyUser, alice)}, "shuffle", alice, nil, false},
		{"queue change rule leaves viewing", []store.PermissionRule{rule("queue change", store.DenyUser, alice)}, "queue view", alice, nil, true},
		{"queue group covers shuffle", []store.PermissionRule{rule("queue", store.AllowRole, dj)}, "shuffle", alice, []snowflake.ID{dj}, true},
		{"controls covers loop", []store.PermissionRule{rule("controls", store.DenyRole, muted)}, "loop", alice, []snowflake.ID{muted}, false},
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

func (f fakeRules) AddRule(context.Context, store.PermissionRule) error { return f.err }

func (f fakeRules) RemoveRules(context.Context, snowflake.ID, string, snowflake.ID) (int, error) {
	return 0, f.err
}

func rulesPlays(t *testing.T, rules RuleStore) *plays {
	t.Helper()
	if rules == nil {
		db, err := store.Open(context.Background(), t.TempDir()+"/o.db")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		rules = db
	}
	return &plays{rules: rules, clock: clock.NewFake(time.Unix(0, 0)), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestEditRules(t *testing.T) {
	const bob = snowflake.ID(42)
	type step struct {
		sub, command string
		target       snowflake.ID
		isUser       bool
		want         string // a phrase the reply contains
		ok           bool   // green success, else a red private note
	}
	tests := []struct {
		name  string
		steps []step
		after []store.PermissionRule
	}{
		{"allow a role", []step{{"allow", "play", dj, false, "Only members with <@&10>", true}},
			[]store.PermissionRule{rule("play", store.AllowRole, dj)}},
		{"deny a role", []step{{"deny", "controls", muted, false, "<@&12> can't use controls", true}},
			[]store.PermissionRule{rule("controls", store.DenyRole, muted)}},
		{"deny a user", []step{{"deny", "all", bob, true, "<@42> can't use all", true}},
			[]store.PermissionRule{rule("all", store.DenyUser, bob)}},
		{"unknown command", []step{{"deny", "settings", dj, false, "Pick a command", false}}, nil},
		{"clear one target", []step{
			{"allow", "skip", dj, false, "", true},
			{"deny", "skip", muted, false, "", true},
			{"clear", "skip", muted, false, "named <@&12>", true},
		}, []store.PermissionRule{rule("skip", store.AllowRole, dj)}},
		{"clear a user", []step{
			{"deny", "skip", bob, true, "", true},
			{"clear", "skip", bob, true, "named <@42>", true},
		}, nil},
		{"clear all of a command", []step{
			{"allow", "skip", dj, false, "", true},
			{"deny", "skip", muted, false, "", true},
			{"allow", "play", dj, false, "", true},
			{"clear", "skip", 0, false, "every rule for skip", true},
		}, []store.PermissionRule{rule("play", store.AllowRole, dj)}},
		{"nothing to clear", []step{{"clear", "queue", 0, false, "nothing to clear", false}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := rulesPlays(t, nil)
			for _, s := range tt.steps {
				r := p.editRules(context.Background(), permGuild, s.sub, s.command, s.target, s.isUser)
				color := (*r.msg.Embeds)[0].Color
				if s.ok != (color == colorSuccess) || s.ok == r.ephemeral || !strings.Contains(body(r.msg), s.want) {
					t.Fatalf("%s %s: reply %q (color %x, ephemeral %v), want ok=%v containing %q", s.sub, s.command, body(r.msg), color, r.ephemeral, s.ok, s.want)
				}
			}
			got, err := p.rules.Rules(context.Background(), permGuild)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.after) {
				t.Fatalf("rules = %+v, want %+v", got, tt.after)
			}
			for i := range got {
				if got[i] != tt.after[i] {
					t.Fatalf("rules = %+v, want %+v", got, tt.after)
				}
			}
		})
	}
}

func TestEditRulesStoreError(t *testing.T) {
	p := rulesPlays(t, fakeRules{err: errors.New("disk")})
	for _, sub := range []string{"allow", "deny", "clear"} {
		r := p.editRules(context.Background(), permGuild, sub, "play", dj, false)
		if !r.ephemeral || !strings.Contains(body(r.msg), "went wrong") {
			t.Errorf("%s: reply %q, want a private error", sub, body(r.msg))
		}
	}
	if r := p.showRules(context.Background(), permGuild); !strings.Contains(body(r.msg), "went wrong") {
		t.Errorf("show: reply %q, want a private error", body(r.msg))
	}
}

func TestShowRules(t *testing.T) {
	p := rulesPlays(t, nil)
	ctx := context.Background()
	if got := body(p.showRules(ctx, permGuild).msg); !strings.Contains(got, "No rules") {
		t.Fatalf("empty: %q", got)
	}
	for _, r := range []store.PermissionRule{rule("skip", store.AllowRole, dj), rule("skip", store.DenyUser, 42), rule("all", store.DenyRole, muted)} {
		if err := p.rules.AddRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got := body(p.showRules(ctx, permGuild).msg)
	for _, want := range []string{"**skip** · only: <@&10> · not: <@42>", "**all** · not: <@&12>", "Admins"} {
		if !strings.Contains(got, want) {
			t.Errorf("show = %q, want it to contain %q", got, want)
		}
	}
	if strings.Index(got, "**skip**") > strings.Index(got, "**all**") {
		t.Errorf("show = %q, want commands before groups", got)
	}
}

func TestShowRulesTruncates(t *testing.T) {
	p := rulesPlays(t, nil)
	ctx := context.Background()
	for i := range 300 {
		if err := p.rules.AddRule(ctx, rule(ruleTargets[i%len(ruleTargets)], store.DenyUser, snowflake.ID(1e17+i))); err != nil {
			t.Fatal(err)
		}
	}
	got := body(p.showRules(ctx, permGuild).msg)
	if utf8.RuneCountInString(got) > 4096 || !strings.Contains(got, "more rules.") || !strings.Contains(got, "Admins") {
		t.Errorf("show = %d chars, want ≤4096 with a \"more rules\" line and the admin note:\n%s", utf8.RuneCountInString(got), got)
	}
}

func TestRulesNilStore(t *testing.T) {
	p := &plays{}
	for _, r := range []reply{p.showRules(context.Background(), permGuild), p.editRules(context.Background(), permGuild, "deny", "play", dj, false)} {
		if !r.ephemeral || !strings.Contains(body(r.msg), "aren't available") {
			t.Errorf("reply %q, want a private \"not available\" note", body(r.msg))
		}
	}
}

func TestRuleName(t *testing.T) {
	for _, tt := range []struct{ name, sub, want string }{
		{"queue", "show", "queue view"},
		{"queue", "move", "queue change"},
		{"queue", "clear", "queue change"},
		{"shuffle", "", "shuffle"},
		{"skip", "", "skip"},
	} {
		if got := ruleName(tt.name, tt.sub); got != tt.want {
			t.Errorf("ruleName(%q, %q) = %q, want %q", tt.name, tt.sub, got, tt.want)
		}
	}
}

func TestScopes(t *testing.T) {
	if got, want := scopes("shuffle"), []string{"shuffle", "queue change", "queue", "all"}; !slices.Equal(got, want) {
		t.Errorf("scopes(shuffle) = %v, want %v", got, want)
	}
	if got, want := scopes("play"), []string{"play", "all"}; !slices.Equal(got, want) {
		t.Errorf("scopes(play) = %v, want %v", got, want)
	}
}

func TestRuleChoicesCoverGroups(t *testing.T) {
	for c := range groups {
		if !slices.Contains(ruleTargets, c) || !slices.Contains(ruleTargets, groups[c]) {
			t.Errorf("%s or its group %s is missing from ruleTargets", c, groups[c])
		}
	}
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
		sub     string
		want    string // "" = allowed; else a word the private reply contains
	}{
		{"settings, member", nil, &g, member(0), "settings", "", "admins"},
		{"settings, manage server", nil, &g, member(discord.PermissionManageGuild), "settings", "", ""},
		{"settings, administrator", nil, &g, member(discord.PermissionAdministrator), "settings", "", ""},
		{"denied by a rule", denyAlice, &g, member(0), "skip", "", "/skip"},
		{"admins ignore rules", denyAlice, &g, member(discord.PermissionManageGuild), "skip", "", ""},
		{"paging is never gated", denyAlice, &g, member(0), "", "", ""},
		{"no rule store", nil, &g, member(0), "skip", "", ""},
		{"rules unreadable", fakeRules{err: errors.New("disk")}, &g, member(0), "skip", "", ""},
		{"roles come from the member", fakeRules{rules: []store.PermissionRule{rule("play", store.AllowRole, dj)}}, &g, member(0, dj), "play", "", ""},
		{"@everyone is every member's role", fakeRules{rules: []store.PermissionRule{rule("play", store.DenyRole, permGuild)}}, &g, member(0, dj), "play", "", "/play"},
		{"queue change names the subcommand", fakeRules{rules: []store.PermissionRule{rule("queue change", store.DenyUser, alice)}}, &g, member(0), "queue", "move", "/queue move"},
		{"queue view stays open", fakeRules{rules: []store.PermissionRule{rule("queue change", store.DenyUser, alice)}}, &g, member(0), "queue", "show", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &plays{rules: tt.rules, clock: clock.NewFake(time.Unix(0, 0)), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			var got []discord.MessageCreate
			ok := p.gate(context.Background(), tt.guild, tt.m, tt.command, tt.sub, func(m discord.MessageCreate) error {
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
type stuckRules struct {
	fakeRules // only Rules is used
	started   chan struct{}
}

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
		done <- p.gate(context.Background(), &g, m, "skip", "", func(discord.MessageCreate) error {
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
