package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
)

const (
	choiceTTL     = 60 * time.Second // the "which one?" menu expires after this (SPEC §7.2 step 5)
	choiceCount   = 5                // songs offered in the menu
	handleTimeout = 2 * time.Minute  // bounds one /play or pick, well inside the 15 min token life
	pickPrefix    = "play:"          // custom ID prefix of choice menus
	// suggestTimeout bounds autocomplete; past it the list is empty (SPEC §9 Latency).
	suggestTimeout = 2500 * time.Millisecond
	choiceTextMax  = 100        // Discord's limit on an autocomplete choice's name and value
	altPrefix      = "alt:"     // custom ID prefix of "Not this one?" buttons: alt:<entry id>
	altPickPrefix  = "altpick:" // custom ID prefix of alternatives menus: altpick:<entry id>:<play reply id>
	altCount       = 4          // alternatives offered (SPEC §7.3 step 1)
	staleText      = "That song already played or was removed, so it can't be changed."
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
	return reply{msg: textMsg(colorError, text), ephemeral: true}
}

// request is who asked, and where, for /play or a pick.
type request struct {
	guild, user, channel snowflake.ID // channel: the caller's voice channel
	token                string       // the /play interaction's token, for editing the menu when it expires
	at                   time.Time    // when /play arrived, for the timing log; zero means when play runs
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
	np      *nowPlaying // where /play was used decides where the now-playing message goes
	clock   clock.Clock
	log     *slog.Logger
	edit    func(token string, m discord.MessageUpdate) error // edits an interaction's reply
	rules   RuleStore                                         // nil allows every command

	mu      sync.Mutex
	next    uint64
	pending map[string]*choice // by menu custom ID

	pre prefetches // each user's top autocomplete suggestion, searched ahead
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
	if r.at.IsZero() {
		r.at = p.clock.Now()
	}
	w := p.workers.get(r.guild)
	go func(ctx context.Context) { // join while searching; on failure Enqueue tries again and reports it
		if err := w.Join(ctx, r.channel); err != nil {
			p.log.Debug("Early voice join failed.", "guild", r.guild, "error", err)
		}
	}(ctx)
	var (
		track *search.Track
		res   search.SearchResult
		err   error
	)
	if s, ok := p.take(ctx, r.user, query); ok {
		track, res = s.track, s.res
	} else {
		track, res, err = p.search.Search(ctx, query)
	}
	ctx = player.WithTiming(ctx, r.at, p.clock.Now())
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
	return reply{msg: menu(id, res.Candidates, choiceCount, "I'm not sure which song you meant. Pick one:")}
}

// suggest is /play's autocomplete list for user: "Title — Artist (m:ss)" entries valued
// "dz:<id>", or none when the catalog fails or takes longer than suggestTimeout. The top entry
// is prefetched so picking it plays at once.
func (p *plays) suggest(ctx context.Context, user snowflake.ID, query string) []discord.AutocompleteChoice {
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
	if len(res.tracks) > 0 {
		p.prefetch(user, search.CatalogPrefix+res.tracks[0].ID)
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
	m := textMsg(colorDefault, "This choice expired. Use /play again to search.")
	m.Components = &[]discord.LayoutComponent{}
	if err := p.edit(c.token, m); err != nil {
		p.log.Warn("Could not close an expired choice menu.", "error", err)
	}
}

// pick queues the song chosen from menu id; value is the option's optionValue.
func (p *plays) pick(ctx context.Context, r request, id, value string) reply {
	p.mu.Lock()
	c := p.pending[id]
	switch {
	case c == nil:
		p.mu.Unlock()
		return note(expiredText)
	case c.user != r.user:
		p.mu.Unlock()
		return note("Only the person who searched can pick from this list. Use /play to search yourself.")
	}
	i := chosen(c.cands, choiceCount, value)
	if i < 0 {
		p.mu.Unlock()
		return note("Pick one song from the list.")
	}
	delete(p.pending, id)
	c.timer.Stop()
	p.mu.Unlock()

	t, err := p.resolve(ctx, c.cands[i])
	if err != nil {
		p.log.Warn("No audio for a picked song.", "guild", r.guild, "error", err)
		p.reopen(id, c)
		return note(userError(err) + " You can pick another one from the list.")
	}
	t.Alternatives = without(c.cands, i)
	res := p.enqueue(ctx, r, t)
	if res.ephemeral {
		p.reopen(id, c)
	}
	return res
}

// resolve turns a chosen candidate into a playable track (without alternatives).
func (p *plays) resolve(ctx context.Context, cand search.Candidate) (search.Track, error) {
	ct := cand.Track
	t := search.Track{Title: ct.Title, Artist: ct.Artist, Duration: ct.Duration}
	if cand.Audio != nil { // a catalog-miss choice is already a YouTube video
		t.Audio = *cand.Audio
		return t, nil
	}
	ref, err := p.search.FindAudio(ctx, ct)
	if err != nil {
		return t, err
	}
	t.Audio, t.Catalog = ref, &ct
	return t, nil
}

// without is cands minus the one at i, in a new slice.
func without(cands []search.Candidate, i int) []search.Candidate {
	return append(slices.Clone(cands[:i]), cands[i+1:]...)
}

// alternatives are the other songs entry e could have meant: its stored candidates, or for a
// track without any (an exact autocomplete pick) a catalog search for its title and artist.
func (p *plays) alternatives(ctx context.Context, e player.QueueEntry) ([]search.Candidate, error) {
	if len(e.Track.Alternatives) > 0 || e.Track.Catalog == nil {
		return e.Track.Alternatives, nil
	}
	tracks, err := p.search.Suggest(ctx, e.Track.Title+" "+e.Track.Artist)
	var out []search.Candidate
	for _, ct := range tracks {
		if ct.ID != e.Track.Catalog.ID {
			out = append(out, search.Candidate{Track: ct})
		}
	}
	return out, err
}

// notThis is the ephemeral alternatives menu for entry id, shown when "Not this one?" is clicked
// on play reply msgID (SPEC §7.3 step 1).
func (p *plays) notThis(ctx context.Context, r request, id uint64, msgID snowflake.ID) discord.MessageUpdate {
	text := func(s string) discord.MessageUpdate { return textMsg(colorError, s) }
	e, _, err := p.workers.get(r.guild).Entry(ctx, id)
	if errors.Is(err, player.ErrStale) {
		return text(staleText)
	}
	if err != nil {
		p.log.Warn("Could not look up a queue entry.", "guild", r.guild, "error", err)
		return text("Something went wrong. Try again in a moment.")
	}
	alts, err := p.alternatives(ctx, e)
	if len(alts) == 0 {
		if err != nil {
			p.log.Warn("Could not fetch alternatives.", "guild", r.guild, "error", err)
		}
		return text("I don't have any other songs to offer for this one. Try /play with different words.")
	}
	return menu(fmt.Sprintf("%s%d:%s", altPickPrefix, id, msgID), alts, altCount, "Which song did you mean?")
}

// swap replaces entry id with the alternative whose optionValue is value; a playing entry
// restarts with it (SPEC §7.3 step 2). It returns the caller's answer and, on success, the
// updated play reply.
func (p *plays) swap(ctx context.Context, r request, id uint64, value string) (discord.MessageUpdate, *discord.MessageUpdate) {
	fail := func(s string) (discord.MessageUpdate, *discord.MessageUpdate) { return textMsg(colorError, s), nil }
	w := p.workers.get(r.guild)
	e, _, err := w.Entry(ctx, id)
	if errors.Is(err, player.ErrStale) {
		return fail(staleText)
	}
	var alts []search.Candidate
	if err == nil {
		alts, err = p.alternatives(ctx, e)
	}
	i := chosen(alts, altCount, value)
	switch {
	case err != nil && len(alts) == 0:
		p.log.Warn("Could not swap a song.", "guild", r.guild, "error", err)
		return fail("Something went wrong. Try again in a moment.")
	case i < 0: // the song changed since this menu opened
		return fail("This list is out of date. Click Not this one? again.")
	}
	t, err := p.resolve(ctx, alts[i])
	if err != nil {
		p.log.Warn("No audio for an alternative.", "guild", r.guild, "error", err)
		return fail(userError(err) + " You can pick another one from the list.")
	}
	// The original goes first, so the user can switch back.
	orig := search.Candidate{Track: search.CatalogTrack{Title: e.Track.Title, Artist: e.Track.Artist, Duration: e.Track.Duration}, Audio: &e.Track.Audio}
	if e.Track.Catalog != nil {
		orig = search.Candidate{Track: *e.Track.Catalog}
	}
	t.Alternatives = append([]search.Candidate{orig}, without(alts, i)...)
	if err := w.Replace(ctx, id, t); err != nil {
		if errors.Is(err, player.ErrStale) {
			return fail(staleText)
		}
		p.log.Warn("Could not swap a song.", "guild", r.guild, "error", err)
		return fail("Something went wrong. Try again in a moment.")
	}
	done := textMsg(colorSuccess, fmt.Sprintf("Switched to %s — %s.", t.Title, t.Artist))
	_, pos, err := w.Entry(ctx, id)
	if err != nil { // it finished or was removed just now; the swap itself happened
		return done, nil
	}
	m := queued(t, pos, e.RequestedBy, id)
	return done, &m
}

// enqueue adds t to the guild's queue (the worker joins voice if needed) and builds the reply embed.
func (p *plays) enqueue(ctx context.Context, r request, t search.Track) reply {
	id, pos, err := p.workers.get(r.guild).Enqueue(ctx, r.channel, t, r.user)
	if err != nil {
		p.log.Warn("Could not queue a song.", "guild", r.guild, "error", err)
		if ctx.Err() != nil { // shutting down or timed out, not a voice problem
			return note("Something went wrong. Try again in a moment.")
		}
		return note("I couldn't join your voice channel. Check that I'm allowed to connect and speak there, then try again.")
	}
	return reply{msg: queued(t, pos, r.user, id)}
}

// queued is the play reply (SPEC §11) for queue entry id: title, artist, duration, queue
// position, requester, and a "Not this one?" button when there could be other songs it meant.
func queued(t search.Track, pos int, user snowflake.ID, id uint64) discord.MessageUpdate {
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
	buttons := []discord.LayoutComponent{}
	if t.Catalog != nil || len(t.Alternatives) > 0 { // a pasted link has no alternatives
		buttons = append(buttons, discord.NewActionRow(discord.NewSecondaryButton("Not this one?", altPrefix+strconv.FormatUint(id, 10))))
	}
	return discord.MessageUpdate{
		Content:    &empty,
		Embeds:     &[]discord.Embed{{Title: or(t.Title, "Unknown song"), URL: t.Audio.URL, Fields: fields, Color: colorSuccess, Thumbnail: cover(t)}},
		Components: &buttons,
	}
}

// menu is a select menu of the top n candidates (SPEC §11), valued by optionValue, under text.
func menu(id string, cands []search.Candidate, n int, text string) discord.MessageUpdate {
	var opts []discord.StringSelectMenuOption
	for _, c := range cands[:min(n, len(cands))] {
		label := c.Track.Title + " — " + c.Track.Artist
		if c.Track.Duration > 0 {
			label += " (" + clockTime(c.Track.Duration) + ")"
		}
		opts = append(opts, discord.StringSelectMenuOption{
			Label: cut(label, 100), Value: optionValue(c), Description: cut(c.Track.Album, 100),
		})
	}
	return discord.MessageUpdate{
		Content:    &text,
		Components: &[]discord.LayoutComponent{discord.NewActionRow(discord.NewStringSelectMenu(id, "Choose a song", opts...))},
	}
}

// optionValue identifies c in a menu, so a pick still finds it after the list is rebuilt or
// reordered: its audio URL for a catalog-miss video, else its catalog ID.
func optionValue(c search.Candidate) string {
	if c.Audio != nil {
		return cut(c.Audio.URL, choiceTextMax)
	}
	return search.CatalogPrefix + c.Track.ID
}

// chosen is the index of the candidate with menu value value among the first n, or -1.
func chosen(cands []search.Candidate, n int, value string) int {
	return slices.IndexFunc(cands[:min(n, len(cands))], func(c search.Candidate) bool { return optionValue(c) == value })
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
		p.respond(e.CreateMessage(ephemeral(colorError, msg)))
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		p.respond(err)
		return
	}
	r := request{guild: g, user: e.User().ID, channel: *userCh, token: e.Token(), at: p.clock.Now()}
	query := e.SlashCommandInteractionData().String("query")
	p.np.setChannel(g, e.Channel().ID()) // before enqueueing: starting the song posts there
	p.background(func(ctx context.Context) {
		p.answer(e.Client().Rest, e.ApplicationID(), e.Token(), p.play(ctx, r, query))
	})
}

// inVoice is the component caller's request, or false after telling them why they can't use it.
func (p *plays) inVoice(e *events.ComponentInteractionCreate) (request, bool) {
	if e.GuildID() == nil {
		p.logClick(e, goneText)
		return request{}, false
	}
	g := *e.GuildID()
	userCh := voiceChannel(e.GenericEvent, g, e.User().ID)
	if msg := voiceCheck(userCh, voiceChannel(e.GenericEvent, g, e.ApplicationID())); msg != "" {
		p.refuse(e, msg)
		return request{}, false
	}
	return request{guild: g, user: e.User().ID, channel: *userCh}, true
}

// onPick answers a choice-menu selection by editing the menu into the play reply.
func (p *plays) onPick(e *events.ComponentInteractionCreate) {
	data := e.StringSelectMenuInteractionData()
	r, ok := p.inVoice(e)
	if !ok {
		return
	}
	if len(data.Values) != 1 {
		p.refuse(e, "Pick one song.")
		return
	}
	if err := e.DeferUpdateMessage(); err != nil {
		p.respond(err)
		return
	}
	p.background(func(ctx context.Context) {
		res := p.pick(ctx, r, data.CustomID(), data.Values[0])
		p.logClick(e, updateRefusal(res.msg))
		rest := e.Client().Rest
		if res.ephemeral {
			_, err := rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), followup(res.msg))
			p.respond(err)
			return
		}
		p.respondMsg(rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), res.msg))
	})
}

// onNotThis answers a "Not this one?" click with an ephemeral alternatives menu.
func (p *plays) onNotThis(e *events.ComponentInteractionCreate) {
	id, err := strconv.ParseUint(strings.TrimPrefix(e.Data.CustomID(), altPrefix), 10, 64)
	if err != nil {
		p.logClick(e, goneText)
		return
	}
	r, ok := p.inVoice(e)
	if !ok {
		return
	}
	if err := e.DeferCreateMessage(true); err != nil {
		p.respond(err)
		return
	}
	msgID := e.Message.ID
	p.background(func(ctx context.Context) {
		m := p.notThis(ctx, r, id, msgID)
		p.logClick(e, updateRefusal(m))
		p.respondMsg(e.Client().Rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), m))
	})
}

// onSwap answers an alternatives-menu pick: it swaps the song, answers in the menu, and edits
// the play reply to show the new song.
func (p *plays) onSwap(e *events.ComponentInteractionCreate) {
	data := e.StringSelectMenuInteractionData()
	idText, msgText, _ := strings.Cut(strings.TrimPrefix(data.CustomID(), altPickPrefix), ":")
	id, err := strconv.ParseUint(idText, 10, 64)
	msgID, err2 := snowflake.Parse(msgText)
	if err != nil || err2 != nil || len(data.Values) != 1 {
		p.logClick(e, goneText)
		return
	}
	r, ok := p.inVoice(e)
	if !ok {
		return
	}
	if err := e.DeferUpdateMessage(); err != nil {
		p.respond(err)
		return
	}
	channel := e.Channel().ID()
	p.background(func(ctx context.Context) {
		answer, playReply := p.swap(ctx, r, id, data.Values[0])
		p.logClick(e, updateRefusal(answer))
		if playReply != nil {
			answer.Components = &[]discord.LayoutComponent{}
		}
		rest := e.Client().Rest
		p.respondMsg(rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), answer))
		if playReply != nil {
			p.respondMsg(rest.UpdateMessage(channel, msgID, *playReply))
		}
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
		p.respond(e.AutocompleteResult(p.suggest(p.workers.ctx, e.User().ID, query)))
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
