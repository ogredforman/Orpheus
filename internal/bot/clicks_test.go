package bot

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
)

func TestClickOutcome(t *testing.T) {
	tests := []struct {
		reply discord.MessageUpdate
		want  string
	}{
		{textMsg(colorSuccess, "Paused."), "done"},
		{discord.MessageUpdate{}, "done"},
		{textMsg(colorError, goneText), "stale"},
		{textMsg(colorError, expiredText), "stale"},
		{textMsg(colorError, staleText), "stale"},
		{textMsg(colorError, failedText), "failed"},
		{textMsg(colorError, "Nothing is playing right now."), "refused"},
		{note("Join a voice channel first.").msg, "refused"},
	}
	for _, tt := range tests {
		if got := clickOutcome(updateRefusal(tt.reply)); got != tt.want {
			t.Errorf("%+v: outcome %q, want %q", tt.reply.Embeds, got, tt.want)
		}
	}
	if got := refusal(ephemeral(colorError, "No.").Embeds); got != "No." {
		t.Errorf("refusal of an error reply = %q, want %q", got, "No.")
	}
}
