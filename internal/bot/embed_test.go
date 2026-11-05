package bot

import (
	"errors"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
)

// body is the text of a one-line reply: its embed's description, else its content.
func body(m discord.MessageUpdate) string {
	if m.Embeds != nil && len(*m.Embeds) > 0 {
		return (*m.Embeds)[0].Description
	}
	if m.Content != nil {
		return *m.Content
	}
	return ""
}

func TestEmbedColors(t *testing.T) {
	left := func(err error) player.Event { return player.Event{Kind: player.EventLeft, Err: err} }
	for _, tt := range []struct {
		name   string
		embeds []discord.Embed
		want   int
	}{
		{"note", *note("Nope.").msg.Embeds, colorError},
		{"queued", *queued(search.Track{Title: "Song"}, 1, 1, 1).Embeds, colorSuccess},
		{"confirmation", *textMsg(colorSuccess, "Saved.").Embeds, colorSuccess},
		{"now playing", npMessage(npEvent(player.EventStarted, "Song")).Embeds, colorDefault},
		{"queue empty", npMessage(player.Event{Kind: player.EventFinished}).Embeds, colorDefault},
		{"left idle", npMessage(left(player.ErrIdle)).Embeds, colorDefault},
		{"left crashed", npMessage(left(player.ErrCrashed)).Embeds, colorError},
		{"left voice lost", npMessage(left(fmtWrap(player.ErrVoiceLost))).Embeds, colorError},
		{"queue page", *queuePage(nil, nil, 1).Embeds, colorDefault},
	} {
		if len(tt.embeds) != 1 || tt.embeds[0].Color != tt.want {
			t.Errorf("%s: embeds %+v, want one with color %#x", tt.name, tt.embeds, tt.want)
		}
	}
}

func fmtWrap(err error) error { return errors.Join(errors.New("context"), err) }

func TestFollowup(t *testing.T) {
	f := followup(note("Nope.").msg)
	if f.Flags != discord.MessageFlagEphemeral || len(f.Embeds) != 1 || f.Embeds[0].Description != "Nope." {
		t.Errorf("followup = %+v", f)
	}
}
