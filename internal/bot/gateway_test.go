package bot

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
)

// A channel type disgo doesn't know (type 20 appeared in real use) must decode, not fail: disgo
// v0.19.6 failed it, which dropped the gateway on every connect until Discord reset the token
// (PLAN 3.19). Fails again if disgo is downgraded or regresses.
func TestUnknownChannelTypeDecodes(t *testing.T) {
	channels := func(d gateway.MessageData) []discord.GuildChannel {
		switch e := d.(type) {
		case gateway.EventGuildCreate:
			return e.Channels
		case gateway.EventChannelCreate:
			return []discord.GuildChannel{e.GuildChannel}
		}
		t.Fatalf("decoded as %T", d)
		return nil
	}
	for _, file := range []string{"guild_create_type20.json", "channel_create_type20.json"} {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile("../../testdata/discord/" + file)
			if err != nil {
				t.Fatal(err)
			}
			var m gateway.Message
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			var found bool
			for _, c := range channels(m.D) {
				if u, ok := c.(discord.UnknownChannel); ok && u.Type() == 20 {
					found = true
				}
			}
			if !found {
				t.Error("no type-20 discord.UnknownChannel decoded")
			}
		})
	}
}
