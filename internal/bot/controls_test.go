package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

// TestVoiceCheck walks every command, subcommand, and component that changes playback or the
// queue with a caller outside the bot's voice channel, and checks read-only ones stay open.
func TestVoiceCheck(t *testing.T) {
	cmds := []struct {
		name, sub string
		want      voiceNeed
	}{
		{"play", "", voiceJoin},
		{"pause", "", voiceSame},
		{"resume", "", voiceSame},
		{"skip", "", voiceSame},
		{"stop", "", voiceSame},
		{"queue", "show", voiceNone},
		{"queue", "move", voiceSame},
		{"queue", "swap", voiceSame},
		{"queue", "remove", voiceSame},
		{"queue", "clear", voiceSame},
		{"shuffle", "", voiceSame},
		{"loop", "", voiceSame},
		{"history", "", voiceNone},
		{"settings", "timeouts", voiceNone},
		{"settings", "permissions", voiceNone},
	}
	listed := map[string]bool{}
	for _, c := range cmds {
		listed[c.name] = true
		if got := commandVoice(c.name, c.sub); got != c.want {
			t.Errorf("commandVoice(%q, %q) = %d, want %d", c.name, c.sub, got, c.want)
		}
	}
	for _, c := range commands {
		if !listed[c.CommandName()] {
			t.Errorf("command /%s has no row here: decide its voiceNeed", c.CommandName())
		}
	}

	comps := []struct {
		id   string
		want voiceNeed
	}{
		{pickPrefix + "1", voiceJoin},
		{historyPickID, voiceJoin},
		{npPrefix + "pause", voiceSame},
		{npPrefix + "resume", voiceSame},
		{npPrefix + "skip", voiceSame},
		{npPrefix + "stop", voiceSame},
		{altPrefix + "7", voiceSame},
		{altPickPrefix + "7:9", voiceSame},
		{queuePrefix + "2", voiceNone},
		{historyPrefix + "2", voiceNone},
	}
	for _, c := range comps {
		if got := componentVoice(c.id); got != c.want {
			t.Errorf("componentVoice(%q) = %d, want %d", c.id, got, c.want)
		}
	}

	a, b := snowflake.ID(1), snowflake.ID(2)
	checks := []struct {
		name      string
		need      voiceNeed
		user, bot *snowflake.ID
		want      string // "" = allowed; else a part of the refusal
	}{
		{"none, anywhere", voiceNone, nil, nil, ""},
		{"join, not in voice", voiceJoin, nil, nil, "Join a voice channel first"},
		{"join, bot idle", voiceJoin, &b, nil, ""},
		{"join, other channel", voiceJoin, &b, &a, "already playing in <#1>"},
		{"join, not in voice, bot busy", voiceJoin, nil, &a, "Join a voice channel first"},
		{"join, same channel", voiceJoin, &a, &a, ""},
		{"same, bot idle", voiceSame, &a, nil, "not playing anything"},
		{"same, not in voice", voiceSame, nil, &a, "Join <#1>"},
		{"same, other channel", voiceSame, &b, &a, "Join <#1>"},
		{"same, same channel", voiceSame, &a, &a, ""},
	}
	for _, tt := range checks {
		got := voiceCheck(tt.need, tt.user, tt.bot)
		if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
			t.Errorf("%s: voiceCheck = %q, want %q", tt.name, got, tt.want)
		}
	}
	// Every gated row refuses a caller in another channel and one outside voice.
	for _, need := range []voiceNeed{voiceJoin, voiceSame} {
		if voiceCheck(need, &b, &a) == "" || voiceCheck(need, nil, &a) == "" {
			t.Errorf("voiceCheck(%d) lets a caller outside the bot's channel through", need)
		}
	}
}

func TestControls(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	steps := []struct {
		control   string
		want      string
		ephemeral bool
	}{
		{"pause", "Nothing is playing", true},
		{"stop", "Nothing is playing", true},
		{"play", "", false},
		{"pause", "Paused.", false},
		{"resume", "Resumed.", false},
		{"skip", "Skipped.", false},
		{"skip", "Nothing is playing", true}, // the queue ran out
		{"stop", "Stopped the music", false},
		{"stop", "Nothing is playing", true}, // already left
		{"rewind", "doesn't exist", true},
	}
	for i, s := range steps {
		if s.control == "play" {
			h.p.play(ctx, req(alice), hbfs)
			continue
		}
		res := h.p.control(ctx, guild, s.control)
		if res.ephemeral != s.ephemeral || !strings.Contains(body(res.msg), s.want) {
			t.Errorf("step %d %s = %q (ephemeral %v), want %q (ephemeral %v)", i, s.control, body(res.msg), res.ephemeral, s.want, s.ephemeral)
		}
	}
}

func TestLoop(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()
	steps := []struct {
		choice    string
		want      string
		ephemeral bool
	}{
		{"track", "Nothing is playing", true},
		{"play", "", false},
		{"track", "Looping this song.", false},
		{"queue", "Looping the queue.", false},
		{"off", "Loop is off.", false},
		{"forever", "doesn't exist", true},
	}
	for i, s := range steps {
		if s.choice == "play" {
			h.p.play(ctx, req(alice), hbfs)
			continue
		}
		res := h.p.loop(ctx, guild, s.choice)
		if res.ephemeral != s.ephemeral || !strings.Contains(body(res.msg), s.want) {
			t.Errorf("step %d %s = %q (ephemeral %v), want %q (ephemeral %v)", i, s.choice, body(res.msg), res.ephemeral, s.want, s.ephemeral)
		}
	}
}
