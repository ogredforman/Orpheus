package bot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/audio"
	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
	"github.com/ogredforman/Orpheus/internal/search"
	"github.com/ogredforman/Orpheus/internal/search/deezer"
	"github.com/ogredforman/Orpheus/internal/search/lastfm"
	"github.com/ogredforman/Orpheus/internal/store"
)

const (
	sharedFixtures = "../../testdata/search/fixtures"
	hbfs           = "daft punk harder better faster stronger"
	guild, alice   = snowflake.ID(1), snowflake.ID(100)
	bob            = snowflake.ID(200)
	voiceCh        = snowflake.ID(10)
)

// Two equally good songs: the search isn't confident. Only Song E has audio.
var ambiguous = map[string]string{
	"deezer/" + search.FixtureKey("artist song") + ".json": `{"data":[
		{"id":1,"title":"Song D","duration":200,"rank":500000,"artist":{"name":"Artist"},"album":{"title":"First"}},
		{"id":2,"title":"Song E","duration":3725,"rank":500000,"artist":{"name":"Artist"}}]}`,
	"ytdlp/songs/" + search.FixtureKey("Artist Song E") + ".jsonl": `{"title":"Song E","uploader":"Artist","duration":3725,"webpage_url":"https://yt/e"}`,
	// A clear match with no audio; only another artist's song of that name has audio (PLAN 5.3).
	"deezer/" + search.FixtureKey("artist song y") + ".json": `{"data":[
		{"id":7,"title":"Song Y","duration":200,"rank":900000,"artist":{"name":"Artist"}},
		{"id":8,"title":"Song Y","duration":200,"rank":100000,"artist":{"name":"Other Band"}}]}`,
	"ytdlp/songs/" + search.FixtureKey("Other Band Song Y") + ".jsonl": `{"title":"Song Y","uploader":"Other Band","duration":200,"webpage_url":"https://yt/y-other"}`,
	// One clear match with no audio anywhere.
	"deezer/" + search.FixtureKey("artist song z") + ".json": `{"data":[{"id":9,"title":"Song Z","duration":200,"rank":900000,"artist":{"name":"Artist"}}]}`,
}

// fakeVoice joins instantly; its conns accept every packet.
type fakeVoice struct {
	mu    sync.Mutex
	joins []snowflake.ID
}

func (v *fakeVoice) Join(_ context.Context, _, ch snowflake.ID) (player.VoiceConn, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.joins = append(v.joins, ch)
	return fakeConn{}, nil
}

type fakeConn struct{}

func (fakeConn) WriteOpus([]byte) error      { return nil }
func (fakeConn) Disconnected() <-chan error  { return nil }
func (fakeConn) Close(context.Context) error { return nil }
func (fakeStreamer) Open(context.Context, search.AudioRef) (player.OpusSource, error) {
	return &blockingSource{done: make(chan struct{})}, nil
}

// fakeStreamer's sources never yield a packet, so the first song stays "playing" for the test.
type fakeStreamer struct{}

type blockingSource struct {
	once sync.Once
	done chan struct{}
}

func (s *blockingSource) NextPacket() ([]byte, error) { <-s.done; return nil, io.EOF }
func (s *blockingSource) Close() error                { s.once.Do(func() { close(s.done) }); return nil }

type edit struct {
	token string
	msg   discord.MessageUpdate
}

type harness struct {
	p     *plays
	clock *clock.Fake
	voice *fakeVoice
	mu    sync.Mutex
	edits []edit
}

// newPlays wires plays to the search fakes over dir, a real temp store, and fake voice.
func newPlays(t *testing.T, dir string) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "orpheus.db"))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{clock: clock.NewFake(time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)), voice: &fakeVoice{}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ws := &workers{ctx: ctx, deps: player.Deps{Streamer: fakeStreamer{}, Voice: h.voice, Store: db, Clock: h.clock, Log: log}}
	h.p = &plays{
		search: &search.Searcher{
			Catalog: &deezer.Fake{Dir: dir}, Popularity: &lastfm.Fake{Dir: dir}, Audio: &audio.FakeSearch{Dir: dir}, Clock: h.clock,
		},
		workers: ws, clock: h.clock, log: log, randShuffle: reverse,
		edit: func(token string, m discord.MessageUpdate) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.edits = append(h.edits, edit{token, m})
			return nil
		},
	}
	t.Cleanup(func() {
		cancel()
		ws.wait(context.Background())
		db.Close()
	})
	return h
}

func writeFixtures(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func req(user snowflake.ID) request {
	return request{guild: guild, user: user, channel: voiceCh, token: "tok-" + user.String()}
}

// field returns the embed field named name, or "".
func field(m discord.MessageUpdate, name string) string {
	if m.Embeds == nil || len(*m.Embeds) != 1 {
		return ""
	}
	for _, f := range (*m.Embeds)[0].Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

func options(m discord.MessageUpdate) []discord.StringSelectMenuOption {
	if m.Components == nil || len(*m.Components) != 1 {
		return nil
	}
	row := (*m.Components)[0].(discord.ActionRowComponent)
	return row.Components[0].(discord.StringSelectMenuComponent).Options
}

func menuID(t *testing.T, m discord.MessageUpdate) string {
	t.Helper()
	if m.Components == nil || len(*m.Components) != 1 {
		t.Fatalf("no menu in %+v", m)
	}
	return (*m.Components)[0].(discord.ActionRowComponent).Components[0].(discord.StringSelectMenuComponent).CustomID
}

// buttonID is the custom ID of the reply's one button (Not this one?).
func buttonID(t *testing.T, m discord.MessageUpdate) string {
	t.Helper()
	if m.Components == nil || len(*m.Components) != 1 {
		t.Fatalf("no button in %+v", m)
	}
	return (*m.Components)[0].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent).CustomID
}

// entryID is the queue entry id behind a play reply's Not this one? button.
func entryID(t *testing.T, m discord.MessageUpdate) uint64 {
	t.Helper()
	id, err := strconv.ParseUint(strings.TrimPrefix(buttonID(t, m), altPrefix), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestNotThisOne(t *testing.T) {
	files := map[string]string{
		"ytdlp/songs/" + search.FixtureKey("Artist Song D") + ".jsonl": `{"title":"Song D","uploader":"Artist","duration":200,"webpage_url":"https://yt/d"}`,
	}
	for k, v := range ambiguous {
		files[k] = v
	}
	h := newPlays(t, writeFixtures(t, files))
	ctx := context.Background()
	const replyID = snowflake.ID(555)

	r := h.p.play(ctx, req(alice), "artist song")
	opts := options(r.msg)
	e := opts[slices.IndexFunc(opts, func(o discord.StringSelectMenuOption) bool { return o.Label == "Song E — Artist (1:02:05)" })].Value
	played := h.p.pick(ctx, req(alice), menuID(t, r.msg), e) // playing Song E, alternatives [Song D]
	id := entryID(t, played.msg)

	alts := h.p.notThis(ctx, req(bob), id, replyID) // anyone in the channel may use it
	if got := options(alts); len(got) != 1 || got[0].Label != "Song D — Artist (3:20)" {
		t.Fatalf("alternatives = %+v", got)
	}
	altMenu := menuID(t, alts)
	if want := altPickPrefix + strconv.FormatUint(id, 10) + ":555"; altMenu != want {
		t.Errorf("menu id = %q, want %q", altMenu, want)
	}
	if text, m := h.p.swap(ctx, req(bob), id, "dz:77"); m != nil || !strings.Contains(body(text), "out of date") {
		t.Errorf("unknown swap = %q, %v", body(text), m)
	}

	text, m := h.p.swap(ctx, req(bob), id, options(alts)[0].Value)
	if body(text) != "Switched to Song D — Artist." || m == nil {
		t.Fatalf("swap = %q, %v", body(text), m)
	}
	if (*m.Embeds)[0].Title != "Song D" || field(*m, "Position") != "Playing now" || field(*m, "Requested by") != "<@100>" || entryID(t, *m) != id {
		t.Errorf("updated reply = %+v", *m)
	}
	entry, _, err := h.p.workers.get(guild).Entry(ctx, id)
	if err != nil || entry.Track.Audio.URL != "https://yt/d" {
		t.Fatalf("entry after swap = %+v, %v", entry.Track, err)
	}
	// The original is offered first, so the user can switch back.
	back := options(h.p.notThis(ctx, req(alice), id, replyID))
	if len(back) != 1 || back[0].Label != "Song E — Artist (1:02:05)" {
		t.Fatalf("alternatives after swap = %+v", back)
	}
	// A menu opened before that swap no longer matches: its Song D is now playing.
	if text, _ := h.p.swap(ctx, req(alice), id, options(alts)[0].Value); !strings.Contains(body(text), "out of date") {
		t.Errorf("stale menu swap = %q", body(text))
	}
	if text, _ := h.p.swap(ctx, req(alice), id, back[0].Value); body(text) != "Switched to Song E — Artist." {
		t.Errorf("swap back = %q", body(text))
	}

	const gone = 999 // already played or removed
	if m := h.p.notThis(ctx, req(alice), gone, replyID); body(m) != staleText || m.Components != nil {
		t.Errorf("stale notThis = %+v", m)
	}
	if text, m := h.p.swap(ctx, req(alice), gone, "dz:1"); body(text) != staleText || m != nil {
		t.Errorf("stale swap = %q, %v", body(text), m)
	}
}

func TestNotThisOneFetchesAlternatives(t *testing.T) {
	h := newPlays(t, writeFixtures(t, map[string]string{
		"deezer/" + search.FixtureKey("Song E Artist") + ".json": `{"data":[
			{"id":2,"title":"Song E","duration":3725,"rank":500000,"artist":{"name":"Artist"}},
			{"id":1,"title":"Song D","duration":200,"rank":500000,"artist":{"name":"Artist"}}]}`,
	}))
	ctx := context.Background()
	// An exact autocomplete pick: a catalog match but no stored alternatives.
	ct := search.CatalogTrack{ID: "2", Title: "Song E", Artist: "Artist", Duration: 3725 * time.Second}
	played := h.p.enqueue(ctx, req(alice), search.Track{Title: ct.Title, Artist: ct.Artist, Catalog: &ct, Audio: search.AudioRef{URL: "https://yt/e"}})

	if got := options(h.p.notThis(ctx, req(alice), entryID(t, played.msg), 1)); len(got) != 1 || got[0].Label != "Song D — Artist (3:20)" {
		t.Errorf("fetched alternatives = %+v", got)
	}
}

func TestLinkHasNoNotThisButton(t *testing.T) {
	m := queued(search.Track{Title: "Some video", Audio: search.AudioRef{URL: "https://yt/v"}}, 0, alice, 1)
	if m.Components == nil || len(*m.Components) != 0 {
		t.Errorf("components = %+v, want none", m.Components)
	}
	if th := (*m.Embeds)[0].Thumbnail; th != nil {
		t.Errorf("link thumbnail = %+v, want none", th)
	}
}

func TestQueuedCover(t *testing.T) {
	tr := search.Track{Title: "Song", Audio: search.AudioRef{URL: "https://yt/v"},
		Catalog: &search.CatalogTrack{ID: "1", Cover: "https://cdn/c.jpg"}}
	if th := (*queued(tr, 0, alice, 1).Embeds)[0].Thumbnail; th == nil || th.URL != "https://cdn/c.jpg" {
		t.Errorf("thumbnail = %+v, want the cover", th)
	}
	tr.Catalog.Cover = ""
	if th := (*queued(tr, 0, alice, 1).Embeds)[0].Thumbnail; th != nil {
		t.Errorf("no cover: thumbnail = %+v, want none", th)
	}
}

func TestPlayConfident(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	ctx := context.Background()

	first := h.p.play(ctx, req(alice), hbfs)
	if first.ephemeral {
		t.Fatalf("reply is ephemeral: %s", body(first.msg))
	}
	e := (*first.msg.Embeds)[0]
	if !strings.Contains(e.Title, "Harder") || e.URL == "" {
		t.Errorf("embed title %q url %q", e.Title, e.URL)
	}
	for name, want := range map[string]string{"Artist": "Daft Punk", "Position": "Playing now", "Requested by": "<@100>"} {
		if got := field(first.msg, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if field(first.msg, "Length") == "" {
		t.Error("no Length field")
	}
	if second := h.p.play(ctx, req(bob), hbfs); field(second.msg, "Position") != "#1 in the queue" {
		t.Errorf("second Position = %q", field(second.msg, "Position"))
	}
	if len(h.voice.joins) != 1 || h.voice.joins[0] != voiceCh {
		t.Errorf("joins = %v, want one join of %d", h.voice.joins, voiceCh)
	}
}

func TestPlayNoAudioChoices(t *testing.T) {
	h := newPlays(t, writeFixtures(t, ambiguous))
	r := h.p.play(context.Background(), req(alice), "artist song y")
	if r.msg.Content == nil || !strings.Contains(*r.msg.Content, "couldn't find audio") {
		t.Fatalf("want the no-audio menu, got %+v", r)
	}
	if opts := options(r.msg); len(opts) != 1 || opts[0].Label != "Song Y — Other Band (3:20)" {
		t.Fatalf("options = %+v", opts)
	}
}

func TestPlayChoices(t *testing.T) {
	h := newPlays(t, writeFixtures(t, ambiguous))
	ctx := context.Background()

	r := h.p.play(ctx, req(alice), "artist song")
	if r.ephemeral || r.msg.Embeds != nil {
		t.Fatalf("want a menu, got %+v", r)
	}
	opts := options(r.msg)
	labels := map[string]string{}
	for _, o := range opts {
		labels[o.Label] = o.Value
	}
	if _, ok := labels["Song D — Artist (3:20)"]; !ok || len(opts) != 2 {
		t.Fatalf("options = %+v", opts)
	}
	e, ok := labels["Song E — Artist (1:02:05)"]
	if !ok {
		t.Fatalf("no Song E option in %+v", opts)
	}
	id := menuID(t, r.msg)

	if got := h.p.pick(ctx, req(bob), id, e); !got.ephemeral || !strings.Contains(body(got.msg), "Only the person") {
		t.Errorf("pick by someone else = %+v", got)
	}
	if got := h.p.pick(ctx, req(alice), id, "7"); !got.ephemeral {
		t.Errorf("out-of-range pick = %+v", got)
	}
	d := labels["Song D — Artist (3:20)"] // has no audio: the menu stays open for another pick
	if got := h.p.pick(ctx, req(alice), id, d); !got.ephemeral || !strings.Contains(body(got.msg), "pick another") {
		t.Errorf("pick without audio = %+v", got)
	}
	got := h.p.pick(ctx, req(alice), id, e)
	if got.ephemeral || (*got.msg.Embeds)[0].Title != "Song E" || field(got.msg, "Position") != "Playing now" {
		t.Fatalf("pick = %+v", got)
	}
	if !strings.HasPrefix(buttonID(t, got.msg), altPrefix) {
		t.Error("the menu was not replaced by the Not this one? button")
	}
	if again := h.p.pick(ctx, req(alice), id, e); !again.ephemeral || !strings.Contains(body(again.msg), "expired") {
		t.Errorf("second pick = %+v", again)
	}
	h.clock.Advance(choiceTTL)
	if len(h.edits) != 0 {
		t.Errorf("a picked menu was expired: %+v", h.edits)
	}
}

func TestChoiceExpires(t *testing.T) {
	h := newPlays(t, writeFixtures(t, ambiguous))
	ctx := context.Background()
	id := menuID(t, h.p.play(ctx, req(alice), "artist song").msg)

	h.clock.Advance(choiceTTL - time.Second)
	if len(h.edits) != 0 {
		t.Fatal("menu expired early")
	}
	h.clock.Advance(time.Second)
	if len(h.edits) != 1 || h.edits[0].token != "tok-100" || !strings.Contains(body(h.edits[0].msg), "expired") ||
		len(*h.edits[0].msg.Components) != 0 {
		t.Fatalf("edits = %+v", h.edits)
	}
	if got := h.p.pick(ctx, req(alice), id, "0"); !got.ephemeral || !strings.Contains(body(got.msg), "expired") {
		t.Errorf("pick after expiry = %+v", got)
	}
	if got := h.p.pick(ctx, req(alice), "play:999", "0"); !got.ephemeral {
		t.Errorf("unknown menu = %+v", got)
	}
}

func TestPlayErrors(t *testing.T) {
	h := newPlays(t, writeFixtures(t, ambiguous))
	events := make(chan player.Event, 16)
	h.p.workers.deps.OnEvent = func(e player.Event) { // set before the guild's worker starts
		select {
		case events <- e:
		default:
		}
	}
	tests := []struct{ query, want string }{
		{"artist song z", "couldn't find audio"},
		{"http://127.0.0.1:8080/admin", "couldn't play that link"},
		{"nothing matches this", "couldn't find anything"},
	}
	for _, tt := range tests {
		r := h.p.play(context.Background(), req(alice), tt.query)
		if !r.ephemeral || !strings.Contains(body(r.msg), tt.want) {
			t.Errorf("play(%q) = %+v, want ephemeral %q", tt.query, r, tt.want)
		}
	}
	// Voice is joined during the search (3.1d); with nothing queued the idle timeout leaves.
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.voice.mu.Lock()
		joined := len(h.voice.joins) > 0
		h.voice.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no early voice join during the failed searches")
		}
		time.Sleep(time.Millisecond)
	}
	// Steps run in order, so this returns after the join step has armed the idle timer.
	if _, _, err := h.p.workers.get(guild).Queue(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(5 * time.Minute) // player's default idle timeout
	for {
		select {
		case e := <-events:
			if e.Kind == player.EventLeft {
				if !errors.Is(e.Err, player.ErrIdle) {
					t.Errorf("left with %v, want ErrIdle", e.Err)
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("bot stayed in voice after the idle timeout")
		}
	}
}

func TestClockTimeAndCut(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "0:00", 59 * time.Second: "0:59", 200 * time.Second: "3:20", 3725 * time.Second: "1:02:05"} {
		if got := clockTime(d); got != want {
			t.Errorf("clockTime(%v) = %q, want %q", d, got, want)
		}
	}
	if got := cut("ééééé", 3); got != "éé…" {
		t.Errorf("cut = %q", got)
	}
	if got := cut("abc", 3); got != "abc" {
		t.Errorf("cut = %q", got)
	}
}

// stalledSuggest is a Searcher whose autocomplete lookups hang until cancelled.
type stalledSuggest struct {
	Searcher
	started chan struct{}
}

func (s stalledSuggest) Suggest(ctx context.Context, _ string) ([]search.CatalogTrack, error) {
	s.started <- struct{}{}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSuggest(t *testing.T) {
	long := strings.Repeat("x", 120)
	dir := writeFixtures(t, map[string]string{
		"deezer/" + search.FixtureKey("song") + ".json": `{"data":[` +
			`{"id":7,"title":"Song A","duration":200,"rank":5,"artist":{"name":"Artist"}},` +
			`{"id":8,"title":"` + long + `","duration":61,"rank":4,"artist":{"name":"Artist"}}]}`,
		"ytdlp/songs/" + search.FixtureKey("Artist Song A") + ".jsonl": `{"title":"Song A","uploader":"Artist","duration":200,"webpage_url":"https://yt/a"}`,
	})
	h := newPlays(t, dir)
	ctx := context.Background()

	got := h.p.suggest(ctx, alice, "song")
	if len(got) != 2 {
		t.Fatalf("suggest = %+v, want 2 entries", got)
	}
	first := got[0].(discord.AutocompleteChoiceString)
	if first.Name != "Song A — Artist (3:20)" || first.Value != "dz:7" {
		t.Errorf("first entry = %+v", first)
	}
	if n := len([]rune(got[1].(discord.AutocompleteChoiceString).Name)); n > choiceTextMax {
		t.Errorf("long name is %d runes, want at most %d", n, choiceTextMax)
	}
	if got := h.p.suggest(ctx, alice, ""); got == nil || len(got) != 0 {
		t.Errorf("empty query = %#v, want an empty non-nil list", got)
	}

	// Picking an entry plays exactly that catalog track.
	res := h.p.play(ctx, req(alice), first.Value)
	if res.ephemeral || field(res.msg, "Artist") != "Artist" || !strings.Contains((*res.msg.Embeds)[0].Title, "Song A") {
		t.Errorf("play(dz:7) = %+v", res.msg)
	}
}

func TestSuggestTimeout(t *testing.T) {
	h := newPlays(t, sharedFixtures)
	s := stalledSuggest{h.p.search, make(chan struct{}, 1)}
	h.p.search = s
	done := make(chan []discord.AutocompleteChoice, 1)
	go func() { done <- h.p.suggest(context.Background(), alice, "song") }()
	<-s.started // the deadline is set before the lookup starts
	h.clock.Advance(suggestTimeout)
	select {
	case got := <-done:
		if got == nil || len(got) != 0 {
			t.Errorf("suggest after timeout = %#v, want an empty list", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("suggest did not return after its timeout")
	}
}
