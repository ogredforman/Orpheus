package bot

import (
	"context"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
)

func TestControlCheck(t *testing.T) {
	a, b := snowflake.ID(1), snowflake.ID(2)
	tests := []struct {
		name      string
		user, bot *snowflake.ID
		want      string
	}{
		{"bot not in voice", &a, nil, "not playing anything"},
		{"user not in voice", nil, &a, "Join <#1>"},
		{"other channel", &b, &a, "Join <#1>"},
		{"same channel", &a, &a, ""},
	}
	for _, tt := range tests {
		got := controlCheck(tt.user, tt.bot)
		if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
			t.Errorf("%s: controlCheck = %q, want %q", tt.name, got, tt.want)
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
		if res.ephemeral != s.ephemeral || !strings.Contains(*res.msg.Content, s.want) {
			t.Errorf("step %d %s = %q (ephemeral %v), want %q (ephemeral %v)", i, s.control, *res.msg.Content, res.ephemeral, s.want, s.ephemeral)
		}
	}
}
