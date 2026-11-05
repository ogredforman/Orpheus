package bot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/store"
)

const (
	// historyPrefix is the custom ID prefix of history page buttons: hist:<page>.
	historyPrefix = "hist:"
	// historyPickID is the history view's re-queue menu.
	historyPickID = "histpick"
	// historyPerPage is how many plays one history page lists (SPEC §11).
	historyPerPage = 10
	// maxTimeout caps /settings timeouts, in minutes.
	maxTimeout = 120
)

// historyValue is what re-queues e through /play: its catalog ID, or its source URL.
func historyValue(e store.HistoryEntry) string {
	if e.CatalogID != "" {
		return search.CatalogPrefix + e.CatalogID
	}
	return e.SourceURL
}

// historyPage is page (1-based) of the history view: rows newest first, Previous/Next buttons
// (Next only when more), and a menu to re-queue one of the rows (SPEC §11).
func historyPage(rows []store.HistoryEntry, page int, more bool) discord.MessageUpdate {
	if len(rows) == 0 {
		m := textMsg(colorDefault, "Nothing has been played here yet. Use /play to add a song.")
		m.Components = &[]discord.LayoutComponent{}
		return m
	}
	var b strings.Builder
	var opts []discord.StringSelectMenuOption
	seen := map[string]bool{}
	for i, e := range rows {
		song := cut(or(e.Title, "Unknown song")+" — "+or(e.Artist, "Unknown"), queueLineMax)
		fmt.Fprintf(&b, "**%d.** %s · <@%s> · <t:%d:R>\n", (page-1)*historyPerPage+i+1, song, e.RequestedBy, e.PlayedAt.Unix())
		// Discord rejects a menu with repeated or over-long values, so a song played twice is offered once.
		if v := historyValue(e); v != "" && len(v) <= 100 && !seen[v] {
			seen[v] = true
			opts = append(opts, discord.StringSelectMenuOption{Label: cut(song, 100), Value: v})
		}
	}
	empty := ""
	comps := []discord.LayoutComponent{discord.NewActionRow(
		discord.NewSecondaryButton("Previous", historyPrefix+strconv.Itoa(page-1)).WithDisabled(page == 1),
		discord.NewSecondaryButton("Next", historyPrefix+strconv.Itoa(page+1)).WithDisabled(!more),
	)}
	if len(opts) > 0 {
		comps = append(comps, discord.NewActionRow(discord.NewStringSelectMenu(historyPickID, "Play one of these again", opts...)))
	}
	return discord.MessageUpdate{
		Content:    &empty,
		Embeds:     &[]discord.Embed{{Color: colorDefault, Title: "Recently played", Description: b.String(), Footer: &discord.EmbedFooter{Text: fmt.Sprintf("Page %d", page)}}},
		Components: &comps,
	}
}

// showHistory is page of guild's history view. A page past the end (history only grows, but a
// button can be old) shows the first page instead.
func (p *plays) showHistory(ctx context.Context, guild snowflake.ID, page int) reply {
	page = max(page, 1)
	rows, err := p.workers.deps.Store.History(ctx, guild, (page-1)*historyPerPage, historyPerPage+1)
	if err == nil && len(rows) == 0 && page > 1 {
		page = 1
		rows, err = p.workers.deps.Store.History(ctx, guild, 0, historyPerPage+1)
	}
	if err != nil {
		p.log.Warn("Reading the history failed.", "guild", guild, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	more := len(rows) > historyPerPage
	return reply{msg: historyPage(rows[:min(len(rows), historyPerPage)], page, more)}
}

// setTimeouts saves guild's alone and idle timeouts, in minutes (SPEC §8 Audio).
func (p *plays) setTimeouts(ctx context.Context, guild snowflake.ID, alone, idle int) reply {
	if alone < 1 || idle < 1 || alone > maxTimeout || idle > maxTimeout {
		return note(fmt.Sprintf("Both times are in minutes, from 1 to %d.", maxTimeout))
	}
	// Read-modify-write so fields this command doesn't own keep their values.
	s, err := p.workers.deps.Store.GuildSettings(ctx, guild)
	if err == nil {
		s.AloneTimeout, s.IdleTimeout = time.Duration(alone)*time.Minute, time.Duration(idle)*time.Minute
		err = p.workers.deps.Store.SetGuildSettings(ctx, s)
	}
	if err != nil {
		p.log.Warn("Saving the timeouts failed.", "guild", guild, "error", err)
		return note("Something went wrong. Try again in a moment.")
	}
	text := fmt.Sprintf("Saved. I'll leave the voice channel after %s with nobody else there, and after %s with nothing playing. This applies the next time either one starts counting.",
		plural(alone, "minute"), plural(idle, "minute"))
	return reply{msg: textMsg(colorSuccess, text)}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(n) + " " + unit + "s"
}

// onHistory answers /history with its first page. Anyone may look.
func (p *plays) onHistory(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.showHistory(ctx, g, 1))
	})
}

// onHistoryPage turns the history view to the button's page.
func (p *plays) onHistoryPage(e *events.ComponentInteractionCreate) {
	page, err := strconv.Atoi(strings.TrimPrefix(e.Data.CustomID(), historyPrefix))
	if err != nil || e.GuildID() == nil {
		p.respond(e.CreateMessage(ephemeral(colorError, "That button doesn't work anymore.")))
		return
	}
	g := *e.GuildID()
	if err := e.DeferUpdateMessage(); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		r := e.Client().Rest
		if res := p.showHistory(ctx, g, page); res.ephemeral {
			_, err := r.CreateFollowupMessage(e.ApplicationID(), e.Token(), followup(res.msg))
			p.respond(err)
		} else {
			p.respondMsg(r.UpdateInteractionResponse(e.ApplicationID(), e.Token(), res.msg))
		}
	})
}

// onHistoryPick queues the picked song again as if it had been given to /play, answering in a new
// message so the history view stays.
func (p *plays) onHistoryPick(e *events.ComponentInteractionCreate) {
	data := e.StringSelectMenuInteractionData()
	r, ok := p.inVoice(e)
	if !ok {
		return
	}
	if len(data.Values) != 1 {
		p.respond(e.CreateMessage(ephemeral(colorError, "Pick one song.")))
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	r.token = e.Token()
	p.np.setChannel(r.guild, e.Channel().ID())
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.play(ctx, r, data.Values[0]))
	})
}

// onPermissions answers /settings permissions privately (admin housekeeping). A mentioned target
// is a role when Discord resolved it as one, otherwise a user.
func (p *plays) onPermissions(e *events.ApplicationCommandInteractionCreate, g snowflake.ID, data discord.SlashCommandInteractionData) {
	if data.SubCommandName == nil {
		return
	}
	if err := e.DeferCreateMessage(true); err != nil {
		p.respond(err)
		return
	}
	sub, command := *data.SubCommandName, data.String("command")
	target := data.Snowflake("target")
	if sub == "allow" {
		target = data.Snowflake("role")
	}
	_, isRole := data.Resolved.Roles[target]
	isUser := target != 0 && !isRole
	p.background(func(ctx context.Context) {
		var res reply
		if sub == "show" {
			res = p.showRules(ctx, g)
		} else {
			res = p.editRules(ctx, g, sub, command, target, isUser)
		}
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), res)
	})
}

// onSettings answers /settings timeouts and /settings permissions. Discord limits the command to people who can manage the server.
func (p *plays) onSettings(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	data := e.SlashCommandInteractionData()
	if data.SubCommandGroupName != nil && *data.SubCommandGroupName == "permissions" {
		p.onPermissions(e, g, data)
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.setTimeouts(ctx, g, data.Int("alone"), data.Int("idle")))
	})
}
