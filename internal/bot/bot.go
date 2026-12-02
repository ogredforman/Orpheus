package bot

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/ogredforman/Orpheus/internal/clock"
	"github.com/ogredforman/Orpheus/internal/player"
)

// shutdownTimeout bounds the whole shutdown after SIGINT/SIGTERM (SPEC §7.5 step 6).
const shutdownTimeout = 10 * time.Second

// invitePermissions are what the bot needs in a server (SPEC §7.6 step 5).
const invitePermissions = discord.PermissionViewChannel | discord.PermissionSendMessages |
	discord.PermissionEmbedLinks | discord.PermissionConnect | discord.PermissionSpeak

// Deps are what Run needs from outside Discord.
type Deps struct {
	Streamer player.Streamer
	Store    player.Store
	Rules    RuleStore // who may use which command (ADR 0002)
	Searcher Searcher
	Clock    clock.Clock  // clock.Real() when nil
	Log      *slog.Logger // slog.Default() when nil
}

// Run connects to Discord, registers the slash commands, and serves until ctx is cancelled,
// then stops every guild worker (leaving voice) and closes the gateway within shutdownTimeout.
func Run(ctx context.Context, token string, d Deps) error {
	d.Clock = cmp.Or(d.Clock, clock.Real())
	d.Log = cmp.Or(d.Log, slog.Default())

	v := &Voice{} // filled in once the client exists; no voice events arrive before OpenGateway
	gwLog := newLastErr(d.Log.Handler())
	client, err := disgo.New(token,
		bot.WithLogger(d.Log),
		bot.WithGatewayConfigOpts(
			gateway.WithIntents(gateway.IntentGuilds, gateway.IntentGuildVoiceStates, gateway.IntentGuildMessages),
			gateway.WithLogger(slog.New(gwLog)),
			gateway.WithIdentifyRateLimiter(&stormGuard{clock: d.Clock, log: d.Log, done: ctx.Done(), errs: gwLog}),
		),
		bot.WithCacheConfigOpts(cache.WithCaches(cache.FlagGuilds, cache.FlagChannels, cache.FlagVoiceStates, cache.FlagMembers)),
		DaveOption(),
		v.GatewayOption(),
	)
	if err != nil {
		return fmt.Errorf("discord client: %w", err)
	}
	// client.ID() is 0 until Ready; a bot user's ID is its application ID, known from the token.
	v.Manager, v.Clock, v.UserID, v.Log = client.VoiceManager, d.Clock, client.ApplicationID, d.Log

	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	np := &nowPlaying{log: d.Log, clock: d.Clock,
		post: func(ch snowflake.ID, m discord.MessageCreate) (snowflake.ID, error) {
			msg, err := client.Rest.CreateMessage(ch, m)
			if err != nil {
				return 0, err
			}
			return msg.ID, nil
		},
		edit: func(ch, id snowflake.ID, m discord.MessageUpdate) error {
			_, err := client.Rest.UpdateMessage(ch, id, m)
			return err
		},
		del: func(ch, id snowflake.ID) error { return client.Rest.DeleteMessage(ch, id) }}
	ws := &workers{ctx: workerCtx, deps: player.Deps{Streamer: d.Streamer, Voice: v, Store: d.Store, Clock: d.Clock, Log: d.Log, OnEvent: np.onEvent}}
	p := &plays{search: d.Searcher, workers: ws, np: np, clock: d.Clock, log: d.Log, rules: d.Rules, randShuffle: rand.Shuffle,
		edit: func(token string, m discord.MessageUpdate) error {
			_, err := client.Rest.UpdateInteractionResponse(client.ApplicationID, token, m)
			return err
		}}

	client.AddEventListeners(
		bot.NewListenerFunc(v.OnVoiceStateUpdate),
		bot.NewListenerFunc(func(e *events.GuildVoiceStateUpdate) { onVoiceState(e, ws, client.ApplicationID) }),
		bot.NewListenerFunc(func(e *events.GuildMessageCreate) {
			// The bot's own posts (the re-posted message, Skipped notices) don't move it; its
			// replies to someone's command do.
			if e.Message.Author.ID == client.ApplicationID && e.Message.InteractionMetadata == nil {
				return
			}
			np.onMessage(e.GuildID, e.ChannelID, e.MessageID)
		}),
		bot.NewListenerFunc(func(e *events.ApplicationCommandInteractionCreate) {
			name := e.Data.CommandName()
			answer := func(m discord.MessageCreate) error { return e.CreateMessage(m) }
			sub := ""
			if d, ok := e.Data.(discord.SlashCommandInteractionData); ok && d.SubCommandName != nil {
				sub = *d.SubCommandName
			}
			if !p.gate(workerCtx, e.GuildID(), e.Member(), name, sub, answer) ||
				!p.inChannel(e.GenericEvent, e.GuildID(), e.User().ID, e.ApplicationID(), commandVoice(name, sub), answer) {
				return
			}
			switch {
			case name == "play":
				p.onPlay(e)
			case name == "queue", name == "shuffle":
				p.onQueue(e)
			case name == "loop":
				p.onLoop(e)
			case name == "history":
				p.onHistory(e)
			case name == "settings":
				p.onSettings(e)
			case controls[name].do != nil:
				p.onControl(e)
			default:
				onCommand(e, d.Log)
			}
		}),
		bot.NewListenerFunc(func(e *events.AutocompleteInteractionCreate) {
			if e.Data.CommandName == "play" {
				p.onAutocomplete(e)
			}
		}),
		bot.NewListenerFunc(func(e *events.ComponentInteractionCreate) {
			id := e.Data.CustomID()
			if !p.gate(workerCtx, e.GuildID(), e.Member(), componentCommand(id), "", p.private(e)) ||
				!p.inChannel(e.GenericEvent, e.GuildID(), e.User().ID, e.ApplicationID(), componentVoice(id), p.private(e)) {
				return
			}
			switch {
			case strings.HasPrefix(id, pickPrefix):
				p.onPick(e)
			case strings.HasPrefix(id, altPrefix):
				p.onNotThis(e)
			case strings.HasPrefix(id, altPickPrefix):
				p.onSwap(e)
			case strings.HasPrefix(id, npPrefix):
				p.onButton(e)
			case strings.HasPrefix(id, queuePrefix):
				p.onQueuePage(e)
			case strings.HasPrefix(id, historyPrefix):
				p.onHistoryPage(e)
			case id == historyPickID:
				p.onHistoryPick(e)
			default:
				p.refuse(e, goneText)
			}
		}),
	)

	if _, err := client.Rest.SetGlobalCommands(client.ApplicationID, commands); err != nil {
		client.Close(context.Background())
		return fmt.Errorf("register slash commands: %w", err)
	}
	if err := client.OpenGateway(ctx); err != nil {
		client.Close(context.Background())
		return fmt.Errorf("connect to Discord: %w", err)
	}
	d.Log.Info("Orpheus is online. Add it to a server with the invite link.", "invite", inviteURL(client.ApplicationID))

	<-ctx.Done()
	d.Log.Info("Shutting down.")
	sctx, cancel := deadline(context.Background(), d.Clock, shutdownTimeout)
	defer cancel()
	stopWorkers()
	ws.wait(sctx)
	np.wait(sctx) // workers are gone, so no new events; let the last edits finish
	client.Close(sctx)
	if sctx.Err() != nil {
		d.Log.Warn("Shutdown took too long; exiting anyway.")
	}
	return nil
}

// onCommand answers commands whose handlers don't exist yet (filled in by PLAN 2.14–2.17).
func onCommand(e *events.ApplicationCommandInteractionCreate, log *slog.Logger) {
	err := e.CreateMessage(ephemeral(colorError, "This command isn't ready yet."))
	if err != nil {
		log.Warn("Could not reply to a command.", "command", e.Data.CommandName(), "error", err)
	}
}

// inviteURL is the OAuth2 link that adds the bot to a server with the commands and permissions it needs.
func inviteURL(appID snowflake.ID) string {
	q := url.Values{
		"client_id":   {appID.String()},
		"scope":       {"bot applications.commands"},
		"permissions": {strconv.FormatInt(int64(invitePermissions), 10)},
	}
	return "https://discord.com/oauth2/authorize?" + q.Encode()
}

// deadline is context.WithTimeout on the Clock.
func deadline(parent context.Context, clk clock.Clock, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	t := clk.AfterFunc(d, cancel)
	return ctx, func() { t.Stop(); cancel() }
}

// workers holds one player.Worker per guild, started on first use (SPEC §7.4).
type workers struct {
	ctx  context.Context // cancelled at shutdown; every worker stops and leaves voice
	deps player.Deps

	mu      sync.Mutex
	m       map[snowflake.ID]*player.Worker
	alone   map[snowflake.ID]bool // last value sent (or being sent) to SetAlone
	sending map[snowflake.ID]bool // a setAlone sender goroutine is running
}

// get returns guildID's worker, starting it if needed.
func (ws *workers) get(guildID snowflake.ID) *player.Worker {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if w, ok := ws.m[guildID]; ok {
		return w
	}
	if ws.m == nil {
		ws.m = map[snowflake.ID]*player.Worker{}
	}
	w := player.Start(ws.ctx, guildID, ws.deps)
	ws.m[guildID] = w
	return w
}

// wait blocks until every worker has stopped or ctx is done.
func (ws *workers) wait(ctx context.Context) {
	ws.mu.Lock()
	all := make([]*player.Worker, 0, len(ws.m))
	for _, w := range ws.m {
		all = append(all, w)
	}
	ws.mu.Unlock()
	for _, w := range all {
		select {
		case <-w.Done():
		case <-ctx.Done():
			return
		}
	}
}
