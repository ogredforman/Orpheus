package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/search"
)

const (
	choiceTTL     = 60 * time.Second // the "which one?" menu expires after this (SPEC §7.2 step 5)
	choiceCount   = 5                // songs offered in the menu
	handleTimeout = 2 * time.Minute  // bounds one /play or pick, well inside the 15 min token life
	pickPrefix    = "play:"          // custom ID prefix of choice menus
	// suggestTimeout bounds autocomplete; past it the list is empty (SPEC §9 Latency).
	suggestTimeout = 2500 * time.Millisecond
	choiceTextMax  = 100 // Discord's limit on an autocomplete choice's name and value
)

// Searcher resolves /play input; *search.Searcher implements it.
type Searcher interface {
	Search(ctx context.Context, input string) (*search.Track, search.SearchResult, error)
	FindAudio(ctx context.Context, t search.CatalogTrack) (search.AudioRef, error)
	Suggest(ctx context.Context, query string) ([]search.CatalogTrack, error)
}

// reply is a handler's answer: an edit of the interaction's message, or an ephemeral note to the caller.
type reply struct {
	msg       discord.MessageUpdate
	ephemeral bool
}

func note(text string) reply {
	return reply{msg: discord.MessageUpdate{Content: &text}, ephemeral: true}
}

// request is who asked, and where, for /play or a pick.
type request struct {
	guild, user, channel snowflake.ID // channel: the caller's voice channel
	token                string       // the /play interaction's token, for editing the menu when it expires
}

// choice is an open "which one?" menu.
type choice struct {
	user  snowflake.ID
	token string             // the /play interaction's token, for closing the menu when it expires
	cands []search.Candidate // all ranked candidates; the menu shows the first choiceCount
	timer clock.Timer
}

// plays handles /play and its choice menus.
type plays struct {
	search  Searcher
	workers *workers
	clock   clock.Clock
	log     *slog.Logger
	edit    func(token string, m discord.MessageUpdate) error // edits an interaction's reply

	mu      sync.Mutex
	next    uint64
	pending map[string]*choice // by menu custom ID
}

// voiceCheck returns the caller's error, or "" when they may use /play (SPEC §7.2 step 1).
func voiceCheck(userCh, botCh *snowflake.ID) string {
	if userCh == nil {
		return "Join a voice channel first, then use /play."
	}
	if botCh != nil && *botCh != *userCh {
		return fmt.Sprintf("I'm already playing in <#%s>. Join that channel to add songs.", botCh)
	}
	return ""
}

// play searches for query and queues the song, or opens a choice menu when the search isn't sure.
func (p *plays) play(ctx context.Context, r request, query string) reply {
	track, res, err := p.search.Search(ctx, query)
	if err != nil {
		p.log.Warn("Search failed.", "guild", r.guild, "error", err)
		return note(userError(err))
	}
	if track != nil {
		return p.enqueue(ctx, r, *track)
	}
	if len(res.Candidates) == 0 {
		return note("I couldn't find anything for that. Try different words, or paste a link.")
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	id := pickPrefix + strconv.FormatUint(p.next, 10)
	p.open(id, &choice{user: r.user, token: r.token, cands: res.Candidates})
	return reply{msg: menu(id, res.Candidates)}
}

// suggest is /play's autocomplete list: "Title — Artist (m:ss)" entries valued "dz:<id>", or
// none when the catalog fails or takes longer than suggestTimeout.
func (p *plays) suggest(ctx context.Context, query string) []discord.AutocompleteChoice {
	ctx, cancel := deadline(ctx, p.clock, suggestTimeout)
	defer cancel()
	type result struct {
		tracks []search.CatalogTrack
		err    error
	}
	done := make(chan result, 1) // buffered: a late answer after the timeout must not block
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- result{err: fmt.Errorf("suggest panicked: %v", v)}
			}
		}()
		tracks, err := p.search.Suggest(ctx, query)
		done <- result{tracks, err}
	}()
	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
		res.err = ctx.Err()
	}
	if res.err != nil {
		p.log.Debug("Autocomplete returned nothing.", "error", res.err)
		return []discord.AutocompleteChoice{}
	}
	choices := []discord.AutocompleteChoice{}
	for _, t := range res.tracks[:min(len(res.tracks), 25)] {
		choices = append(choices, discord.AutocompleteChoiceString{
			Name:  cut(fmt.Sprintf("%s — %s (%s)", t.Title, t.Artist, clockTime(t.Duration)), choiceTextMax),
			Value: search.CatalogPrefix + t.ID,
		})
	}
	return choices
}

// open registers menu id with a fresh choiceTTL; the caller holds p.mu.
func (p *plays) open(id string, c *choice) {
	c.timer = p.clock.AfterFunc(choiceTTL, func() { p.expire(id, c) })
	if p.pending == nil {
		p.pending = map[string]*choice{}
	}
	p.pending[id] = c
}

// reopen puts back a menu whose pick failed, so the caller can choose another song.
func (p *plays) reopen(id string, c *choice) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open(id, c)
}

// expire closes an unanswered menu.
func (p *plays) expire(id string, c *choice) {
	p.mu.Lock()
	open := p.pending[id] == c
	delete(p.pending, id)
	p.mu.Unlock()
	if !open {
		return
	}
	text := "This choice expired. Use /play again to search."
	if err := p.edit(c.token, discord.MessageUpdate{Content: &text, Components: &[]discord.LayoutComponent{}}); err != nil {
		p.log.Warn("Could not close an expired choice menu.", "error", err)
	}
}

// pick queues the song chosen from menu id; value is the option's index.
func (p *plays) pick(ctx context.Context, r request, id, value string) reply {
	p.mu.Lock()
	c := p.pending[id]
	switch {
	case c == nil:
		p.mu.Unlock()
		return note("This choice has expired. Use /play again to search.")
	case c.user != r.user:
		p.mu.Unlock()
		return note("Only the person who searched can pick from this list. Use /play to search yourself.")
	}
	i, err := strconv.Atoi(value)
	if err != nil || i < 0 || i >= min(choiceCount, len(c.cands)) {
		p.mu.Unlock()
		return note("Pick one song from the list.")
	}
	delete(p.pending, id)
	c.timer.Stop()
	p.mu.Unlock()

	cand := c.cands[i]
	ct := cand.Track
	t := search.Track{Title: ct.Title, Artist: ct.Artist, Duration: ct.Duration}
	if cand.Audio != nil { // a catalog-miss choice is already a YouTube video
		t.Audio = *cand.Audio
	} else {
		ref, err := p.search.FindAudio(ctx, ct)
		if err != nil {
			p.log.Warn("No audio for a picked song.", "guild", r.guild, "error", err)
			p.reopen(id, c)
			return note(userError(err) + " You can pick another one from the list.")
		}
		t.Audio, t.Catalog = ref, &ct
	}
	for j, a := range c.cands {
		if j != i {
			t.Alternatives = append(t.Alternatives, a)
		}
	}
	res := p.enqueue(ctx, r, t)
	if res.ephemeral {
		p.reopen(id, c)
	}
	return res
}

// enqueue adds t to the guild's queue (the worker joins voice if needed) and builds the reply embed.
func (p *plays) enqueue(ctx context.Context, r request, t search.Track) reply {
	_, pos, err := p.workers.get(r.guild).Enqueue(ctx, r.channel, t, r.user)
	if err != nil {
		p.log.Warn("Could not queue a song.", "guild", r.guild, "error", err)
		if ctx.Err() != nil { // shutting down or timed out, not a voice problem
			return note("Something went wrong. Try again in a moment.")
		}
		return note("I couldn't join your voice channel. Check that I'm allowed to connect and speak there, then try again.")
	}
	return reply{msg: queued(t, pos, r.user)}
}

// queued is the play reply (SPEC §11): title, artist, duration, queue position, requester.
func queued(t search.Track, pos int, user snowflake.ID) discord.MessageUpdate {
	yes := true
	where := "Playing now"
	if pos > 0 { // Enqueue returns 0 when the song started playing
		where = fmt.Sprintf("#%d in the queue", pos)
	}
	fields := []discord.EmbedField{{Name: "Artist", Value: or(t.Artist, "Unknown"), Inline: &yes}}
	if t.Duration > 0 {
		fields = append(fields, discord.EmbedField{Name: "Length", Value: clockTime(t.Duration), Inline: &yes})
	}
	fields = append(fields,
		discord.EmbedField{Name: "Position", Value: where, Inline: &yes},
		discord.EmbedField{Name: "Requested by", Value: "<@" + user.String() + ">", Inline: &yes},
	)
	empty := ""
	return discord.MessageUpdate{
		Content:    &empty,
		Embeds:     &[]discord.Embed{{Title: or(t.Title, "Unknown song"), URL: t.Audio.URL, Fields: fields}},
		Components: &[]discord.LayoutComponent{},
	}
}

// menu is the "which one?" select menu of the top choiceCount candidates (SPEC §11).
func menu(id string, cands []search.Candidate) discord.MessageUpdate {
	var opts []discord.StringSelectMenuOption
	for i, c := range cands[:min(choiceCount, len(cands))] {
		label := c.Track.Title + " — " + c.Track.Artist
		if c.Track.Duration > 0 {
			label += " (" + clockTime(c.Track.Duration) + ")"
		}
		opts = append(opts, discord.StringSelectMenuOption{
			Label: cut(label, 100), Value: strconv.Itoa(i), Description: cut(c.Track.Album, 100),
		})
	}
	text := "I'm not sure which song you meant. Pick one:"
	return discord.MessageUpdate{
		Content:    &text,
		Components: &[]discord.LayoutComponent{discord.NewActionRow(discord.NewStringSelectMenu(id, "Choose a song", opts...))},
	}
}

// userError is the plain-language message for a search failure; causes stay in the logs.
func userError(err error) string {
	switch {
	case errors.Is(err, search.ErrBadURL):
		return "I couldn't play that link. Check that it's a public page with audio or video."
	case errors.Is(err, search.ErrNoAudio):
		return "I found that song but couldn't find audio for it. Try a different search, or paste a link."
	}
	return "Something went wrong while searching. Try again in a moment."
}

// clockTime formats d as m:ss, or h:mm:ss from an hour up.
func clockTime(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// cut shortens s to at most n runes (Discord's label and description limit).
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// voiceChannel is userID's voice channel in guildID, from the cache.
func voiceChannel(e *events.GenericEvent, guildID, userID snowflake.ID) *snowflake.ID {
	vs, ok := e.Client().Caches.VoiceState(guildID, userID)
	if !ok {
		return nil
	}
	return vs.ChannelID
}

// onPlay answers /play: voice check, defer, then search and edit the reply (SPEC §7.2).
func (p *plays) onPlay(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil { // /play is guild-only; never trust that blindly
		return
	}
	g := *e.GuildID()
	userCh := voiceChannel(e.GenericEvent, g, e.User().ID)
	if msg := voiceCheck(userCh, voiceChannel(e.GenericEvent, g, e.ApplicationID())); msg != "" {
		p.respond(e.CreateMessage(discord.MessageCreate{Content: msg, Flags: discord.MessageFlagEphemeral}))
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	r := request{guild: g, user: e.User().ID, channel: *userCh, token: e.Token()}
	query := e.SlashCommandInteractionData().String("query")
	p.background(func(ctx context.Context) {
		res := p.play(ctx, r, query)
		rest := e.Client().Rest
		if res.ephemeral {
			p.respond(rest.DeleteInteractionResponse(e.ApplicationID(), e.Token()))
			_, err := rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), discord.MessageCreate{Content: *res.msg.Content, Flags: discord.MessageFlagEphemeral})
			p.respond(err)
			return
		}
		p.respondMsg(rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), res.msg))
	})
}

// onPick answers a choice-menu selection by editing the menu into the play reply.
func (p *plays) onPick(e *events.ComponentInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	g := *e.GuildID()
	data := e.StringSelectMenuInteractionData()
	userCh := voiceChannel(e.GenericEvent, g, e.User().ID)
	if msg := voiceCheck(userCh, voiceChannel(e.GenericEvent, g, e.ApplicationID())); msg != "" || len(data.Values) != 1 {
		p.respond(e.CreateMessage(discord.MessageCreate{Content: or(msg, "Pick one song."), Flags: discord.MessageFlagEphemeral}))
		return
	}
	if err := e.DeferUpdateMessage(); err != nil {
		p.respond(err)
		return
	}
	r := request{guild: g, user: e.User().ID, channel: *userCh}
	p.background(func(ctx context.Context) {
		res := p.pick(ctx, r, data.CustomID(), data.Values[0])
		rest := e.Client().Rest
		if res.ephemeral {
			_, err := rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), discord.MessageCreate{Content: *res.msg.Content, Flags: discord.MessageFlagEphemeral})
			p.respond(err)
			return
		}
		p.respondMsg(rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), res.msg))
	})
}

// onAutocomplete answers /play's query autocomplete off the gateway goroutine.
func (p *plays) onAutocomplete(e *events.AutocompleteInteractionCreate) {
	query := e.Data.String("query")
	go func() {
		defer func() {
			if v := recover(); v != nil {
				p.log.Error("Autocomplete crashed.", "panic", v, "stack", string(debug.Stack()))
			}
		}()
		p.respond(e.AutocompleteResult(p.suggest(p.workers.ctx, query)))
	}()
}

// background runs f off the gateway goroutine (searches take seconds), within handleTimeout and
// shutdown, and turns a panic into a log line so user input can't crash the process.
func (p *plays) background(f func(ctx context.Context)) {
	go func() {
		defer func() {
			if v := recover(); v != nil {
				p.log.Error("A /play handler crashed.", "panic", v, "stack", string(debug.Stack()))
			}
		}()
		ctx, cancel := deadline(p.workers.ctx, p.clock, handleTimeout)
		defer cancel()
		f(ctx)
	}()
}

func (p *plays) respond(err error) {
	if err != nil {
		p.log.Warn("Could not reply to an interaction.", "error", err)
	}
}

func (p *plays) respondMsg(_ *discord.Message, err error) { p.respond(err) }
