package bot

import (
	"context"
	"slices"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

func TestAlone(t *testing.T) {
	const self, human, otherBot, uncached snowflake.ID = 1, 2, 3, 4
	ch, other := snowflake.ID(10), snowflake.ID(11)
	in := func(user, c snowflake.ID) discord.VoiceState { return discord.VoiceState{UserID: user, ChannelID: &c} }
	isBot := func(id snowflake.ID) bool { return id == self || id == otherBot }

	tests := []struct {
		name   string
		states []discord.VoiceState
		want   bool
	}{
		{"empty guild", nil, true},
		{"only the bot", []discord.VoiceState{in(self, ch)}, true},
		{"bot and another bot", []discord.VoiceState{in(self, ch), in(otherBot, ch)}, true},
		{"human in the channel", []discord.VoiceState{in(self, ch), in(human, ch)}, false},
		{"human in another channel", []discord.VoiceState{in(self, ch), in(human, other)}, true},
		{"human not in voice", []discord.VoiceState{in(self, ch), {UserID: human}}, true},
		{"uncached user counts as human", []discord.VoiceState{in(self, ch), in(uncached, ch)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := alone(slices.Values(tt.states), ch, isBot); got != tt.want {
				t.Errorf("alone = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSetAloneWithoutWorker(t *testing.T) {
	ws := &workers{ctx: context.Background()}
	ws.setAlone(1, true)
	if len(ws.m) != 0 || ws.sending[1] {
		t.Errorf("setAlone started a worker or sender for a guild without one")
	}
}
