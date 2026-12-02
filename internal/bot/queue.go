package bot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/player"
)

const (
	// queuePrefix is the custom ID prefix of queue page buttons: queue:<page>.
	queuePrefix = "queue:"
	// queuePerPage is how many waiting songs one queue page lists (SPEC §11).
	queuePerPage = 10
	// queueLineMax caps one song's "Title — Artist" so a full page stays far under the embed limit.
	queueLineMax = 100
)

// queuePage is page (1-based, clamped to the pages there are) of the queue view (SPEC §11):
// now playing, up to queuePerPage waiting songs, the total length, and Previous/Next buttons.
func queuePage(now *player.QueueEntry, q []player.QueueEntry, page int) discord.MessageUpdate {
	if now == nil && len(q) == 0 {
		m := textMsg(colorDefault, "Nothing is playing and the queue is empty. Use /play to add a song.")
		m.Components = &[]discord.LayoutComponent{}
		return m
	}
	pages := max(1, (len(q)+queuePerPage-1)/queuePerPage)
	page = min(max(page, 1), pages)

	var b strings.Builder
	var total time.Duration
	if now != nil {
		total += now.Track.Duration
		fmt.Fprintf(&b, "**Now playing:** %s\n\n", queueLine(*now))
	}
	for _, e := range q {
		total += e.Track.Duration
	}
	if len(q) == 0 {
		b.WriteString("Nothing is waiting after this song.")
	}
	for i := (page - 1) * queuePerPage; i < min(page*queuePerPage, len(q)); i++ {
		fmt.Fprintf(&b, "**%d.** %s\n", i+1, queueLine(q[i]))
	}
	songs := "songs"
	if len(q) == 1 {
		songs = "song"
	}
	empty := ""
	buttons := []discord.LayoutComponent{discord.NewActionRow(
		discord.NewSecondaryButton("Previous", queuePrefix+strconv.Itoa(page-1)).WithDisabled(page == 1),
		discord.NewSecondaryButton("Next", queuePrefix+strconv.Itoa(page+1)).WithDisabled(page == pages),
	)}
	return discord.MessageUpdate{
		Content: &empty,
		Embeds: &[]discord.Embed{{
			Color:       colorDefault,
			Title:       "Queue",
			Description: b.String(),
			Footer:      &discord.EmbedFooter{Text: fmt.Sprintf("Page %d/%d · %d %s waiting · %s total", page, pages, len(q), songs, clockTime(total))},
		}},
		Components: &buttons,
	}
}

// queueLine is one song of the queue view: title, artist, length, and who asked for it.
func queueLine(e player.QueueEntry) string {
	t := e.Track
	s := cut(or(t.Title, "Unknown song")+" — "+or(t.Artist, "Unknown"), queueLineMax)
	if t.Duration > 0 {
		s += " (" + clockTime(t.Duration) + ")"
	}
	return s + " · <@" + e.RequestedBy.String() + ">"
}

// showQueue is page of guild's queue view.
func (p *plays) showQueue(ctx context.Context, guild snowflake.ID, page int) reply {
	now, q, err := p.workers.get(guild).Queue(ctx)
	if err != nil {
		p.log.Warn("Reading the queue failed.", "guild", guild, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	return reply{msg: queuePage(now, q, page)}
}

// reorder runs /queue move (a to b) or /queue swap (a with b) on guild's queue, with a plain
// error when a position doesn't exist (SPEC §8 Commands).
func (p *plays) reorder(ctx context.Context, guild snowflake.ID, sub string, a, b int) reply {
	w := p.workers.get(guild)
	var err error
	switch sub {
	case "move":
		err = w.Move(ctx, a, b)
	case "swap":
		err = w.Swap(ctx, a, b)
	default:
		return note("That queue command doesn't exist.")
	}
	_, q, qerr := w.Queue(ctx)
	switch {
	case errors.Is(err, player.ErrPosition) && qerr == nil:
		bad := a
		if a >= 1 && a <= len(q) {
			bad = b
		}
		return positionNote(q, bad, sub)
	case err == nil && qerr == nil && max(a, b) <= len(q):
		text := fmt.Sprintf("Moved %s to spot %d.", title(q[b-1]), b)
		if sub == "swap" {
			text = fmt.Sprintf("Swapped %s (now %d) and %s (now %d).", title(q[a-1]), a, title(q[b-1]), b)
		}
		return reply{msg: textMsg(colorSuccess, text)}
	case err == nil:
		return reply{msg: textMsg(colorSuccess, "Done.")}
	}
	p.log.Warn("Changing the queue failed.", "guild", guild, "command", sub, "error", errors.Join(err, qerr))
	return note("Something went wrong. Try again in a moment.")
}

// remove runs /queue remove on guild's queue, naming the removed song.
func (p *plays) remove(ctx context.Context, guild snowflake.ID, pos int) reply {
	w := p.workers.get(guild)
	e, err := w.Remove(ctx, pos)
	if err == nil {
		return reply{msg: textMsg(colorSuccess, fmt.Sprintf("Removed %s from spot %d.", title(e), pos))}
	}
	if errors.Is(err, player.ErrPosition) {
		if _, q, qerr := w.Queue(ctx); qerr == nil {
			return positionNote(q, pos, "remove")
		}
	}
	p.log.Warn("Changing the queue failed.", "guild", guild, "command", "remove", "error", err)
	return note("Something went wrong. Try again in a moment.")
}

// clear runs /queue clear on guild's queue, saying how many songs it removed.
func (p *plays) clear(ctx context.Context, guild snowflake.ID) reply {
	n, err := p.workers.get(guild).Clear(ctx)
	switch {
	case err != nil:
		p.log.Warn("Changing the queue failed.", "guild", guild, "command", "clear", "error", err)
		return note("Something went wrong. Try again in a moment.")
	case n == 0:
		return note("The queue is already empty, so there's nothing to clear.")
	case n == 1:
		return reply{msg: textMsg(colorSuccess, "Cleared 1 song from the queue.")}
	}
	return reply{msg: textMsg(colorSuccess, fmt.Sprintf("Cleared %d songs from the queue.", n))}
}

// shuffle runs /shuffle on guild's queue once.
func (p *plays) shuffle(ctx context.Context, guild snowflake.ID) reply {
	n, err := p.workers.get(guild).Shuffle(ctx, p.randShuffle)
	switch {
	case err != nil:
		p.log.Warn("Changing the queue failed.", "guild", guild, "command", "shuffle", "error", err)
		return note("Something went wrong. Try again in a moment.")
	case n == 0:
		return note("The queue is empty, so there's nothing to shuffle.")
	case n == 1:
		return note("There's only one song in the queue, so there's nothing to shuffle.")
	}
	return reply{msg: textMsg(colorSuccess, fmt.Sprintf("Shuffled %d songs in the queue.", n))}
}

// positionNote explains that spot bad isn't in queue q, for the queue command verb.
func positionNote(q []player.QueueEntry, bad int, verb string) reply {
	if len(q) == 0 {
		return note("The queue is empty, so there's nothing to " + verb + ".")
	}
	songs := "songs"
	if len(q) == 1 {
		songs = "song"
	}
	return note(fmt.Sprintf("There's no song at spot %d. The queue has %d %s, numbered 1 to %d. Use /queue show to see them.", bad, len(q), songs, len(q)))
}

func title(e player.QueueEntry) string { return or(e.Track.Title, "Unknown song") }

// onQueue answers /queue show, move, swap, remove, and clear, and /shuffle. Anyone may look; only people in the bot's voice
// channel may change it.
func (p *plays) onQueue(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	data := e.SlashCommandInteractionData()
	sub := data.CommandName() // "shuffle" has no subcommands
	if data.SubCommandName != nil {
		sub = *data.SubCommandName
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		var res reply
		switch sub {
		case "show":
			res = p.showQueue(ctx, g, 1)
		case "remove":
			res = p.remove(ctx, g, data.Int("position"))
		case "clear":
			res = p.clear(ctx, g)
		case "shuffle":
			res = p.shuffle(ctx, g)
		default:
			first, second := "from", "to"
			if sub == "swap" {
				first, second = "a", "b"
			}
			res = p.reorder(ctx, g, sub, data.Int(first), data.Int(second))
		}
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), res)
	})
}

// onQueuePage turns the queue view to the button's page, re-reading the queue.
func (p *plays) onQueuePage(e *events.ComponentInteractionCreate) {
	page, err := strconv.Atoi(strings.TrimPrefix(e.Data.CustomID(), queuePrefix))
	if err != nil || e.GuildID() == nil {
		p.refuse(e, goneText)
		return
	}
	g := *e.GuildID()
	if !p.acked(e, e.DeferUpdateMessage()) {
		return
	}
	p.background(func(ctx context.Context) {
		r := e.Client().Rest
		res := p.showQueue(ctx, g, page)
		p.logClick(e, updateRefusal(res.msg))
		if res.ephemeral {
			_, err := r.CreateFollowupMessage(e.ApplicationID(), e.Token(), followup(res.msg))
			p.respond(err)
		} else {
			p.respondMsg(r.UpdateInteractionResponse(e.ApplicationID(), e.Token(), res.msg))
		}
	})
}
