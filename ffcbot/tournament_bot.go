package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	mrand "math/rand"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Discord side of tournaments (tournament.go has the rules). All changes run under b.mu, like match reports.

const ChampionRoleName = "FFC Champion"

// Batch 16 (owner): players use /tournament, mods /tournament-admin (hidden from regular members; the bot's
// CanRunTournament check is the real gate).
var tournamentCommand = &discordgo.ApplicationCommand{
	Name: "tournament", Description: "Tournaments: join, leave, see the bracket",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "join", Description: "Join this server's open tournament"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "leave", Description: "Leave the tournament (after the start you lose your remaining sets)"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "drop", Description: "Same as /tournament leave"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "bracket", Description: "Show the bracket / standings",
			Options: []*discordgo.ApplicationCommandOption{tournamentPickOption}}, // batch 17c: pickers.go
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "next-set", Description: "Your next set: who, friend code, deadline (only you see it)"}, // batch 59 (P34)
	},
}

var tournamentAdminCommand = &discordgo.ApplicationCommand{
	Name: "tournament-admin", Description: "This server's mods: run a tournament", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "create", Description: "Create a tournament (sign-ups open)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "Tournament name", Required: true, MaxLength: 60},
				{Type: discordgo.ApplicationCommandOptionString, Name: "format", Description: "Format (leave out: pick it on a short form)", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Double elimination", Value: FormatDoubleElim}, {Name: "Swiss", Value: FormatSwiss},
					{Name: "Round robin", Value: FormatRoundRobin}}},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "best_of", Description: "Battles per set (leave out: pick it on a short form)", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Best of 1", Value: 1}, {Name: "Best of 3", Value: 3}, {Name: "Best of 5", Value: 5}}},
				{Type: discordgo.ApplicationCommandOptionString, Name: "signup_deadline", Description: "When sign-ups close: pick one, or type e.g. saturday 8pm (Eastern)", Autocomplete: true},
				{Type: discordgo.ApplicationCommandOptionString, Name: "starts_at", Description: "When it starts, for the Discord event (default: the sign-up deadline)", Autocomplete: true}, // batch 17c
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "round_hours", Description: "Hours to play each set (0 = no deadline)", MinValue: ptrF(0), MaxValue: 720},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "swiss_rounds", Description: "Swiss rounds (default: chosen by the number of players)", MinValue: ptrF(1), MaxValue: 15},
				{Type: discordgo.ApplicationCommandOptionString, Name: "seeding", Description: "Seeding", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "By rating", Value: "elo"}, {Name: "Random", Value: "random"}}},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "bracket_reset", Description: "Grand final again if the losers-bracket player wins it (default: only from the short form)"},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "check_in_minutes", Description: "Check-in before the start (0 = none)", MinValue: ptrF(0), MaxValue: 1440},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "noshow_minutes", Description: "Minutes to select Ready once a set opens; a no-show loses to a ready opponent (0 = off)", MinValue: ptrF(0), MaxValue: 1440},
				{Type: discordgo.ApplicationCommandOptionString, Name: "tier_limit", Description: "The highest tier allowed; mods are told if a team breaks it", Choices: tierChoices("No limit")}, // batch 177
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "start", Description: "Close sign-ups, seed and post the bracket (asks first)"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "manage", Description: "The tournament card: edit, players, check-in, sets (step by step)"}, // batch 59
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "forfeit", Description: "Remove a player: they forfeit their remaining sets (asks first)",
			Options: []*discordgo.ApplicationCommandOption{{Type: discordgo.ApplicationCommandOptionString, Name: "player", Description: "The player (pick from the list)", Required: true, Autocomplete: true}}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "set-result", Description: "Set or correct a set's result",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "The set (pick from the list, or type #n from the bracket)", Required: true, MinValue: ptrF(1), Autocomplete: true},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battle wins of the first-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battle wins of the second-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "next-round", Description: "Swiss and round robin: start the next round"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "cancel", Description: "Cancel the tournament (asks first)"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "export", Description: "The bracket and results as JSON and CSV files (only you see them)",
			Options: []*discordgo.ApplicationCommandOption{tournamentPickOption}}, // batch 17c: tournament_export.go
	},
}

func ptrF(v float64) *float64 { return &v }

func subOpts(d discordgo.ApplicationCommandInteractionData) (string, []*discordgo.ApplicationCommandInteractionDataOption) {
	if len(d.Options) == 0 {
		return "", nil
	}
	return d.Options[0].Name, d.Options[0].Options
}

func optBool(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) (bool, bool) {
	for _, o := range opts {
		if o.Name == name && o.Type == discordgo.ApplicationCommandOptionBoolean {
			return o.BoolValue(), true
		}
	}
	return false, false
}

// cmdTournament: /tournament (players: admin false) and /tournament-admin (mods: admin true).
func (b *Bot) cmdTournament(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData, admin bool) {
	sub, opts := subOpts(d)
	mod := map[string]bool{"create": true, "start": true, "forfeit": true, "set-result": true, "next-round": true, "cancel": true, "export": true,
		"manage": true} // batch 59: the tournament card (tourn59.go)
	if mod[sub] != admin {
		return // not a subcommand of that command
	}
	if admin && !CanRunTournament(g, i.Member) {
		b.replyEphemeral(i, "Only this server's mods can do that.")
		return
	}
	switch sub {
	case "create":
		b.tCreate(i, g, opts)
	case "join":
		b.tJoin(i, g)
	case "leave":
		b.tLeave(i, g)
	case "drop":
		b.tDrop(i, g)
	case "start":
		b.tStart(i, g)
	case "bracket":
		b.tBracket(i, g, optString(opts, "tournament"))
	case "next-set": // batch 59 (P34): tourn59.go
		b.deferPrivate(i)
		b.showNextSet(i, g)
	case "forfeit":
		b.tForfeit(i, g, opts)
	case "set-result":
		b.tSetResult(i, g, opts)
	case "next-round":
		b.tNextRound(i, g)
	case "cancel":
		b.tCancel(i, g)
	case "export":
		b.tExport(i, g, opts)
	case "manage":
		b.showTCard(i, g, "")
	}
}

func (b *Bot) zone() *time.Location {
	if r := b.cfg().SeasonRule(); r.Loc != nil {
		return r.Loc
	}
	return time.UTC
}

// tCreate: /mod tournament create. Batch 59 (U11): only the name is needed: without format or best_of the mod gets
// the short create card (tourn59.go, the typed options filled in); with both, it is created at once as before.
func (b *Bot) tCreate(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	t := &Tournament{GuildID: g.GuildID, Name: strings.TrimSpace(optString(opts, "name")), Format: optString(opts, "format"), BestOf: int(optInt(opts, "best_of")),
		Seeding: optString(opts, "seeding"), RoundHours: int(optInt(opts, "round_hours")), SwissRounds: int(optInt(opts, "swiss_rounds")),
		CreatedBy: i.Member.User.ID}
	t.Rated = false // owner 2026-12-09: no tournament gives Elo (and so no match XP); results still show in brackets
	t.BracketReset, _ = optBool(opts, "bracket_reset")
	t.CheckInMinutes = int(optInt(opts, "check_in_minutes"))
	t.NoShowMinutes = int(optInt(opts, "noshow_minutes"))
	if t.Seeding == "" {
		t.Seeding = "elo"
	}
	t.TierLimit, _ = parseTierCode(optString(opts, "tier_limit"))
	if t.Name != "" && (t.Format == "" || t.BestOf == 0) {
		b.createCardFromCommand(i, g, t, optString(opts, "signup_deadline"), optString(opts, "starts_at"), hasOpt(opts, "bracket_reset"))
		return
	}
	b.defer_(i, true)
	if t.Name == "" || (t.Format != FormatDoubleElim && t.Format != FormatSwiss && t.Format != FormatRoundRobin) || !ValidBestOf(t.BestOf) {
		b.editReply(i, "Pick a name, a format and best of 1, 3 or 5.")
		return
	}
	if raw := optString(opts, "signup_deadline"); raw != "" {
		dl, ok := ParseWhen(raw, b.now(), b.zone()) // batch 17c: presets or free text (when.go)
		if !ok || !dl.After(b.now()) {
			b.editReply(i, "Sign-up deadline must be a future time: pick one from the list, or type e.g. `saturday 8pm` or `"+whenExample(b.now(), b.zone())+"` (Eastern).")
			return
		}
		t.SignupDeadline = dl
	}
	var startsAt time.Time // batch 17c: the Discord event's start (tournament_event.go)
	if raw := optString(opts, "starts_at"); raw != "" {
		at, ok := ParseWhen(raw, b.now(), b.zone())
		if !ok || !at.After(b.now()) {
			b.editReply(i, "The start must be a future time: pick one from the list, or type e.g. `saturday 8pm` or `"+whenExample(b.now(), b.zone())+"` (Eastern).")
			return
		}
		startsAt = at
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	text, comps := b.createTournament(ctx, g, i.Member.User.ID, t, startsAt)
	b.editReplyComps(i, text, comps)
}

// createTournament creates t (checked) with the Discord event's start, posts the sign-up post and the Tournament
// news ping (batch 59, P2), and logs it; the answer for the mod. Caller holds b.mu. Shared by the typed command and
// the create card (batch 59, U11).
func (b *Bot) createTournament(ctx context.Context, g *GuildConfig, mod string, t *Tournament, startsAt time.Time) (string, []discordgo.MessageComponent) {
	if g.TournamentChannel == "" && g.BattleChannel == "" {
		return "No tournament channel is set yet. Set one with `/mod setup channels tournament_channel:`.", nil
	}
	if err := b.store.CreateTournament(ctx, t); err != nil {
		if errors.Is(err, ErrActiveTournament) {
			return "This server already has a tournament in sign-ups or running. Finish or cancel it first.", nil
		}
		log.Printf("create tournament: %v", err)
		return "Couldn't create it. Try again.", nil
	}
	log.Printf("tournament %d created in %s by %s", t.ID, g.GuildID, mod)
	if !startsAt.IsZero() {
		_ = b.store.SaveTournamentEvent(ctx, TEvent{TID: t.ID, StartsAt: startsAt})
	}
	b.renderTournament(ctx, t)
	b.announceSignups(ctx, t) // batch 59 (P2): pings only the opt-in Tournament news role
	dl := ""
	if !t.SignupDeadline.IsZero() {
		dl = " Sign-ups close " + WhenConfirm(t.SignupDeadline) + "."
	}
	b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTournament, Target: strconv.FormatInt(t.ID, 10)}, fmt.Sprintf("%s created the tournament **%s**.", mention(mod), escapeName(t.Name)))
	if !startsAt.IsZero() {
		dl += " Starts " + WhenConfirm(startsAt) + "."
	}
	join, comps := "Players join with `/tournament join`.", []discordgo.MessageComponent{}
	if t.BracketMsg != "" && t.BracketChannel != "" {
		// Batch 53 (wording audit M53) linked the sign-up post; batch 55 (U16): a link button instead.
		join = "Players join with **Sign up** on the post or `/tournament join`."
		comps = linkRow("Open sign-up post", "https://discord.com/channels/"+g.GuildID+"/"+t.BracketChannel+"/"+t.BracketMsg)
	}
	return fmt.Sprintf("Created **%s**. %s%s Start it with `/mod tournament start`.%s", escapeName(t.Name), join, dl,
		b.eventLine(ctx, t)), comps
}

func (b *Bot) tJoin(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	b.joinDeferred(i, g)
}

// joinDeferred is /tournament join after the private defer (batch 52: the Sign up button defers first, T15).
func (b *Bot) joinDeferred(i *discordgo.InteractionCreate, g *GuildConfig) {
	ctx, cancel := b.ctx()
	defer cancel()
	// Batch 36 (red team): the game-server calls (up to 10 s each) run before the bot-wide lock is taken, so a slow
	// game server never holds up reports, buttons and the tick; the sign-up checks are made again under the lock.
	open := func() (*Tournament, string) {
		t, err := b.store.ActiveTournament(ctx, g.GuildID)
		if err != nil || t == nil || t.State != TStateSignup {
			return nil, "There's no tournament taking sign-ups here right now."
		}
		if !t.SignupDeadline.IsZero() && b.now().After(t.SignupDeadline) {
			return nil, "Sign-ups for **" + escapeName(t.Name) + "** are closed."
		}
		return t, ""
	}
	if _, msg := open(); msg != "" {
		b.editReply(i, msg)
		return
	}
	user := i.Member.User.ID
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if len(ps) == 0 {
		b.editReply(i, "Link your game first (`/link`), then join.")
		return
	}
	if b.bannedSet(ctx)[user] {
		b.editReply(i, "A banned game can't join tournaments.")
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel = b.ctx() // Batch 51 (bot audit T1): a fresh one after b.mu (the game-server calls used the first)
	defer cancel()
	t, msg := open()
	if msg != "" {
		b.editReply(i, msg)
		return
	}
	rating := StartRating
	if rs, err := b.store.Ratings(ctx); err == nil && rs[user] != nil {
		rating = rs[user].Rating
	}
	ok, err := b.store.AddPlayer(ctx, t.ID, user, rating)
	if err != nil {
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	if !ok {
		b.editReply(i, "You're already in **"+escapeName(t.Name)+"**.")
		return
	}
	b.eventData(ctx, EventTSignup, 0, t.GuildID, map[string]any{"tournament": t.ID}) // batch 38
	b.renderTournament(ctx, t)
	b.editReply(i, "You're in **"+escapeName(t.Name)+"**. Good luck!")
}

func (b *Bot) tLeave(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	b.leaveDeferred(i, g)
}

// leaveDeferred is /tournament leave after the private defer (batch 52, bot audit T15).
func (b *Bot) leaveDeferred(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	b.leaveLocked(ctx, i, g)
}

// leaveLocked is /tournament leave after the defer, under b.mu (batch 52: tDrop uses it too, bot audit T15). Batch 55
// (U14): leave works any time; once sign-ups are closed (check-in, or the tournament runs) it can't be taken back, so
// the player confirms first (leaveDo).
func (b *Bot) leaveLocked(ctx context.Context, i *discordgo.InteractionCreate, g *GuildConfig) {
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || (t.State != TStateSignup && t.State != TStateCheckIn && t.State != TStateRunning) {
		b.editReply(i, "There's no tournament here to leave.")
		return
	}
	user := i.Member.User.ID
	if t.State != TStateSignup {
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			b.editReply(i, "Couldn't read the tournament. Try again.")
			return
		}
		if !playingIn(ps, user) {
			b.editReply(i, "You're not playing in **"+escapeName(t.Name)+"**.")
			return
		}
		b.editReplyComps(i, LeavePromptText(t), confirmRow("Leave", discordgo.DangerButton, fmt.Sprintf("%slv:%d:%s", b17Prefix, t.ID, user),
			"Stay", b17Prefix+"ls:"+user))
		return
	}
	ok, err := b.store.RemovePlayer(ctx, t.ID, user)
	if err != nil { // Batch 52 (bot audit T11): a DB error isn't "You weren't signed up."
		log.Printf("tournament %d leave: %v", t.ID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	if !ok {
		b.editReply(i, "You weren't signed up.")
		return
	}
	b.renderTournament(ctx, t)
	b.editReply(i, "You've left **"+escapeName(t.Name)+"**.")
}

// playingIn: user is a player of the tournament who hasn't dropped out.
func playingIn(ps []TPlayer, user string) bool {
	for _, p := range ps {
		if p.ID == user && !p.Dropped {
			return true
		}
	}
	return false
}

// seedRand: the draw of tournament t, the same however often its start is tried.
func seedRand(t *Tournament) *mrand.Rand {
	return mrand.New(mrand.NewSource(t.CreatedAt.UnixNano() + t.ID))
}

// SeedPlayers orders players by rating (desc, ties drawn with rnd, by id without) or randomly, and numbers the seeds from 1.
func SeedPlayers(ps []TPlayer, seeding string, rnd *mrand.Rand) []TPlayer {
	out := append([]TPlayer(nil), ps...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if rnd != nil {
		rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	}
	if seeding != "random" || rnd == nil {
		sort.SliceStable(out, func(i, j int) bool { return out[i].Rating > out[j].Rating })
	}
	for k := range out {
		out[k].Seed = k + 1
	}
	return out
}

// tStart: /mod tournament start asks first (batch 55, U5): a private "Start Winter Cup with 12 players?" with Start
// and Not yet; tStartDo runs it after Start.
func (b *Bot) tStart(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || (t.State != TStateSignup && t.State != TStateCheckIn) {
		b.editReply(i, "There's no tournament in sign-ups here.")
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil || len(ps) < 2 {
		b.editReply(i, "A tournament needs at least 2 players.")
		return
	}
	text, yes := StartPrompt(t, ps)
	if yes == "" {
		b.editReply(i, text)
		return
	}
	mod := i.Member.User.ID
	b.editReplyComps(i, text, confirmRow(yes, discordgo.PrimaryButton, fmt.Sprintf("%sts:%d:%s:%s", b17Prefix, t.ID, t.State, mod),
		"Not yet", b17Prefix+"tk:"+mod))
}

// tStartDo: the start (or the check-in) after the mod selected Start on the prompt for tournament tid in state.
func (b *Bot) tStartDo(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, state string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || (t.State != TStateSignup && t.State != TStateCheckIn) {
		b.editReply(i, "There's no tournament in sign-ups here.")
		return
	}
	if t.ID != tid || t.State != state {
		b.editReply(i, ChangedMeanwhileText)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil || len(ps) < 2 {
		b.editReply(i, "A tournament needs at least 2 players.")
		return
	}
	if t.State == TStateSignup && t.CheckInMinutes > 0 {
		if !b.openCheckIn(ctx, t, ps) {
			b.editReply(i, "Couldn't post the check-in message, so check-in has not started. Check that I can write in the tournament channel, then try again.")
			return
		}
		b.editReply(i, fmt.Sprintf("Check-in is open until %s. Players select **Check in**; run `/mod tournament start` again to start early.", ts(t.CheckInEnds, "f"))) // batch 52 (bot audit T12): with the date
		return
	}
	if t.State == TStateCheckIn {
		ps = CheckedIn(ps)
		if len(ps) < 2 {
			b.editReply(i, "Fewer than 2 players have checked in.")
			return
		}
	}
	if msg := b.startTournament(ctx, t, ps); msg != "" {
		b.editReply(i, msg)
		return
	}
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActTournament}, fmt.Sprintf("%s started **%s** with %d players.", mention(i.Member.User.ID), escapeName(t.Name), len(ps)))
	b.editReply(i, fmt.Sprintf("**%s** has started with %d players.", escapeName(t.Name), len(ps)))
}

// CheckedIn: the players who checked in.
func CheckedIn(ps []TPlayer) []TPlayer {
	var out []TPlayer
	for _, p := range ps {
		if p.CheckedIn {
			out = append(out, p)
		}
	}
	return out
}

// openCheckIn starts the check-in phase: a post with a Check in button, pinging the signed-up players.
// Batch 100: false = the post failed; the tournament stays in sign-ups (without the button nobody could check in, and it
// was then cancelled).
func (b *Bot) openCheckIn(ctx context.Context, t *Tournament, ps []TPlayer) bool {
	t.State, t.CheckInEnds = TStateCheckIn, b.now().Add(time.Duration(t.CheckInMinutes)*time.Minute)
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	msg, err := b.sendTo(b.tChannel(t), CheckInText(t, ps), CheckInButtons(t), firstN(ids, 100))
	if err != nil {
		log.Printf("tournament %d: check-in post: %v", t.ID, err)
		t.State, t.CheckInEnds = TStateSignup, time.Time{}
		return false
	}
	t.CheckInChannel, t.CheckInMsg = msg.ChannelID, msg.ID
	b.saveTournamentLogged(t) // batch 52 (bot audit T11): was `_ =`
	b.renderTournament(ctx, t)
	return true
}

// saveTournamentLogged saves t with a fresh 5 s context and logs a failure (batch 52, bot audit T11: these saves
// were `_ =`, and the caller's context may be spent by the posts before them).
func (b *Bot) saveTournamentLogged(t *Tournament) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.store.SaveTournament(ctx, t); err != nil {
		log.Printf("save tournament %d: %v", t.ID, err)
		return false
	}
	return true
}

// closeCancelled (batch 52, bot audit T13): after a cancel, the check-in post loses its Check in button and its
// "select Check in by" line, and the pairing posts of the sets still open lose their Ready button.
func (b *Bot) closeCancelled(ctx context.Context, t *Tournament) {
	if t.CheckInMsg != "" {
		if ps, err := b.store.Players(ctx, t.ID); err == nil {
			text, empty := CheckInText(t, ps), []discordgo.MessageComponent{}
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
				Components: &empty, AllowedMentions: noMentions()}); err != nil {
				log.Printf("check-in edit %d: %v", t.ID, err)
			}
		}
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return
	}
	codes := b.cachedCodeMap()
	for _, m := range ms {
		if m.MsgID == "" || m.State != TMPlayable {
			continue
		}
		text, empty := PairingText(t, m, codes), []discordgo.MessageComponent{}
		if err := b.editPairingPost(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text, Components: &empty,
			AllowedMentions: noMentions()}, false); err != nil {
			log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
		}
	}
}

func firstN(ids []string, n int) []string {
	if len(ids) > n {
		return ids[:n]
	}
	return ids
}

// startTournament seeds ps, builds the bracket and opens it. msg != "" is an error for the mod.
func (b *Bot) startTournament(ctx context.Context, t *Tournament, ps []TPlayer) string {
	// Players who didn't check in are left out.
	all, _ := b.store.Players(ctx, t.ID)
	keep := map[string]bool{}
	for _, p := range ps {
		keep[p.ID] = true
	}
	for _, p := range all {
		if !keep[p.ID] {
			_, _ = b.store.RemovePlayer(ctx, t.ID, p.ID)
		}
	}
	// Ratings at the start (fresh, for seeding and Swiss tiebreaks).
	if rs, err := b.store.Ratings(ctx); err == nil {
		for k := range ps {
			if r := rs[ps[k].ID]; r != nil {
				ps[k].Rating = r.Rating
			}
		}
	}
	ps = SeedPlayers(ps, t.Seeding, seedRand(t))
	if err := b.store.SavePlayers(ctx, t.ID, ps); err != nil {
		return "Couldn't save the seeds. Try again."
	}
	var ms []*TMatch
	if t.Format == FormatDoubleElim {
		ms = NewDoubleElim(len(ps), t.BracketReset)
	} else if t.SwissRounds == 0 {
		t.SwissRounds = SwissRounds(len(ps))
	}
	t.State, t.StartedAt, t.Round = TStateRunning, b.now(), 1
	switch t.Format {
	case FormatSwiss:
		ms = SwissRoundMatches(nil, ps, 1)
	case FormatRoundRobin:
		ids := make([]string, len(ps))
		for k, p := range ps {
			ids[k] = p.ID
		}
		ms = NewRoundRobin(ids)
	}
	if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
		return "Couldn't save the bracket. Try again."
	}
	if err := b.store.SaveTournament(ctx, t); err != nil {
		return "Couldn't start it. Try again."
	}
	if t.CheckInMsg != "" {
		text := CheckInText(t, ps)
		empty := []discordgo.MessageComponent{}
		_, _ = b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
			Components: &empty, AllowedMentions: noMentions()})
	}
	log.Printf("tournament %d started with %d players", t.ID, len(ps))
	b.advance(ctx, t)
	return ""
}

// checkInTick starts tournaments whose check-in time is over (with the players who checked in; fewer than 2 =
// cancelled). Caller holds b.mu.
func (b *Bot) checkInTick(ctx context.Context) {
	ts_, err := b.store.CheckInTournaments(ctx)
	if err != nil {
		return
	}
	for _, t := range ts_ {
		if b.now().Before(t.CheckInEnds) {
			continue
		}
		ps, err := b.store.Players(ctx, t.ID)
		if err != nil {
			continue
		}
		in := CheckedIn(ps)
		if len(in) < 2 {
			t.State, t.FinishedAt = TStateCancelled, b.now()
			if !b.saveTournamentLogged(t) { // batch 52 (bot audit T11): tried again at the next tick
				continue
			}
			b.closeCancelled(ctx, t) // batch 52 (bot audit T13)
			_, _ = b.sendTo(b.tChannel(t), "**"+escapeName(t.Name)+"** was cancelled: fewer than 2 players checked in.", nil, nil)
			b.renderTournament(ctx, t)
			b.modLog(ctx, t.GuildID, "**"+escapeName(t.Name)+"** was cancelled: fewer than 2 players checked in.")
			continue
		}
		if msg := b.startTournament(ctx, t, in); msg == "" {
			b.modLog(ctx, t.GuildID, fmt.Sprintf("**%s** started after check-in with %d players.", escapeName(t.Name), len(in)))
		}
	}
}

// onCheckInButton: a signed-up player checks in.
func (b *Bot) onCheckInButton(i *discordgo.InteractionCreate, customID string) {
	tid, err := strconv.ParseInt(strings.TrimPrefix(customID, "tci:"), 10, 64)
	if err != nil {
		return
	}
	b.ackUpdate(i)
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil || t.State != TStateCheckIn {
		b.followup(i, "Check-in is closed.")
		return
	}
	ps, err := b.store.Players(ctx, tid)
	if err != nil {
		return
	}
	found, fresh := false, false
	for k := range ps {
		if ps[k].ID == i.Member.User.ID {
			fresh = fresh || !ps[k].CheckedIn
			ps[k].CheckedIn, found = true, true
		}
	}
	if !found {
		b.followup(i, "You're not signed up for this tournament.")
		return
	}
	if err := b.store.SavePlayers(ctx, tid, ps); err == nil && fresh {
		b.eventData(ctx, EventTCheckIn, 0, t.GuildID, map[string]any{"tournament": t.ID}) // batch 38: once per player
	}
	text := CheckInText(t, ps)
	comps := CheckInButtons(t)
	_, _ = b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
		Components: &comps, AllowedMentions: noMentions()})
	b.followup(i, "You're checked in. Good luck!")
}

// tDrop: /tournament drop is /tournament leave since batch 55 (U14: one Leave; kept so the old command still works).
func (b *Bot) tDrop(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.tLeave(i, g)
}

// leaveDo: the player selected Leave on the prompt (tournament tid): check-in = off the list, running = out, with
// their remaining sets forfeited (the old /tournament drop).
func (b *Bot) leaveDo(i *discordgo.InteractionCreate, g *GuildConfig, tid int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || t.ID != tid {
		b.editReply(i, "That tournament is over.")
		return
	}
	user := i.Member.User.ID
	if t.State != TStateRunning {
		ok, err := b.store.RemovePlayer(ctx, t.ID, user)
		if err != nil {
			log.Printf("tournament %d leave: %v", t.ID, err)
			b.editReply(i, "Couldn't save that. Try again.")
			return
		}
		if !ok {
			b.editReply(i, "You weren't signed up.")
			return
		}
		b.renderTournament(ctx, t)
		b.editReply(i, "You've left **"+escapeName(t.Name)+"**.")
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the tournament. Try again.")
		return
	}
	found := false
	for k := range ps {
		if ps[k].ID == user && !ps[k].Dropped {
			ps[k].Dropped, found = true, true
		}
	}
	if !found {
		b.editReply(i, "You're not playing in **"+escapeName(t.Name)+"**.")
		return
	}
	if err := b.store.SavePlayers(ctx, t.ID, ps); err != nil { // Batch 52 (bot audit T11): was `_ =`
		log.Printf("tournament %d drop: %v", t.ID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	b.advance(ctx, t)
	b.modLog(ctx, g.GuildID, fmt.Sprintf("%s left **%s** (they lose their remaining sets).", mention(user), escapeName(t.Name)))
	b.editReply(i, "You left **"+escapeName(t.Name)+"**. You lose your remaining sets.")
}

// SwissRoundMatches: the next round's matches (keys after the existing ones). Byes are decided at once.
func SwissRoundMatches(existing []*TMatch, ps []TPlayer, round int) []*TMatch {
	ids := make([]string, 0, len(ps))
	rating := map[string]float64{}
	active := map[string]bool{}
	for _, p := range ps {
		ids = append(ids, p.ID)
		rating[p.ID] = p.Rating
		if !p.Dropped {
			active[p.ID] = true
		}
	}
	st := SwissStandings(ids, rating, existing)
	pairs := SwissPair(st, active)
	out := append([]*TMatch(nil), existing...)
	for _, pr := range pairs {
		m := &TMatch{Key: len(out), Bracket: BracketSwiss, Round: round, A: pr[0], B: pr[1], State: TMPlayable}
		if pr[1] == ByeID {
			m.State, m.Winner, m.Loser, m.DecidedBy = TMDone, pr[0], ByeID, "bye"
		}
		out = append(out, m)
	}
	return out
}

// advance: settle the bracket, open newly playable sets (deadline, pairing post), progress Swiss rounds, finish.
func (b *Bot) advance(ctx context.Context, t *Tournament) {
	if t.State != TStateRunning {
		b.renderTournament(ctx, t)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		return
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return
	}
	dropped := map[string]bool{}
	seeds := make([]string, len(ps))
	for _, p := range ps {
		if p.Dropped {
			dropped[p.ID] = true
		}
		if p.Seed >= 1 && p.Seed <= len(ps) {
			seeds[p.Seed-1] = p.ID
		}
	}
	champion := ""
	switch t.Format {
	case FormatDoubleElim:
		ResolveDoubleElim(ms, seeds, dropped)
		champion = DoubleElimChampion(ms)
	case FormatRoundRobin:
		round, over := AdvanceRoundRobin(ms, t.Round, dropped, activeCount(ps))
		t.Round = round
		if over {
			ids := make([]string, 0, len(ps))
			rating := map[string]float64{}
			for _, p := range ps {
				ids = append(ids, p.ID)
				rating[p.ID] = p.Rating
			}
			champion = SwissChampion(RoundRobinStandings(ids, rating, ms), dropped)
		}
	default:
		ForfeitDropped(ms, dropped)
		if roundDone(ms, t.Round) {
			if t.Round >= t.SwissRounds || activeCount(ps) < 2 {
				ids := make([]string, 0, len(ps))
				rating := map[string]float64{}
				for _, p := range ps {
					ids = append(ids, p.ID)
					rating[p.ID] = p.Rating
				}
				champion = SwissChampion(SwissStandings(ids, rating, ms), dropped)
			} else {
				t.Round++
				ms = SwissRoundMatches(ms, ps, t.Round)
			}
		}
	}
	now := b.now()
	var started []*TMatch
	for _, m := range ms {
		if m.State == TMPlayable && m.PlayableAt.IsZero() {
			m.PlayableAt = now
			if t.RoundHours > 0 {
				m.Deadline = now.Add(time.Duration(t.RoundHours) * time.Hour)
			}
			started = append(started, m)
		}
	}
	// Batch 52 (bot audit T4): the tournament row (its round, or finished with the champion) and its sets are
	// saved in one transaction BEFORE the pairing posts and the champion announcement (was: the round's sets
	// first and the row afterwards, its error only logged, so a failed second write paired the round again or
	// announced the champion again).
	done := champion != "" && champion != ByeID
	was := b.firstFinish(ctx, t.ID)
	if was == nil {
		was = t.reopened // its end was never saved
	}
	if done {
		t.State, t.Champion, t.FinishedAt = TStateFinished, champion, b.now()
		if was != nil {
			t.FinishedAt = was.at // a correction doesn't start the 24 hours again
		}
	}
	if err := b.store.SaveTournamentAndTMatches(ctx, t, ms); err != nil {
		log.Printf("save tournament %d: %v", t.ID, err)
		return
	}
	for _, m := range started { // batch 38: a set became playable
		b.eventData(ctx, EventTSetStarted, 0, t.GuildID, map[string]any{"tournament": t.ID, "set": m.Key, "round": m.Round, "bracket": m.Bracket})
	}
	b.postPairings(ctx, t, ms)
	if done {
		if err := b.saveFinish(ctx, t); err != nil {
			log.Printf("tournament %d: save its end: %v", t.ID, err)
		}
	}
	switch {
	case done && was == nil:
		b.finishTournament(ctx, t, champion)
	case done && was.champion != champion:
		b.correctChampion(ctx, t, was.champion)
	}
	if err := b.store.SaveTournament(ctx, t); err != nil {
		log.Printf("save tournament %d: %v", t.ID, err)
	}
	b.renderTournament(ctx, t)
}

func roundDone(ms []*TMatch, round int) bool {
	any := false
	for _, m := range ms {
		if (m.Bracket == BracketSwiss || m.Bracket == BracketRoundRobin) && m.Round == round {
			any = true
			if m.State != TMDone {
				return false
			}
		}
	}
	return any
}

func activeCount(ps []TPlayer) int {
	n := 0
	for _, p := range ps {
		if !p.Dropped {
			n++
		}
	}
	return n
}

func (b *Bot) tChannel(t *Tournament) string {
	g := b.guild(t.GuildID)
	if g == nil {
		return ""
	}
	if g.TournamentChannel != "" {
		return g.TournamentChannel
	}
	return g.BattleChannel
}

// postPairings posts a pairing message for each playable set without one, and edits only the ones whose text or
// buttons changed (MsgHash).
func (b *Bot) postPairings(ctx context.Context, t *Tournament, ms []*TMatch) {
	ch := b.tChannel(t)
	codes := b.cachedCodeMap() // batch 52 (bot audit T1): no game API call under b.mu
	dirty := false
	for _, m := range ms {
		if m.A == ByeID || m.B == ByeID || m.NotNeeded {
			continue
		}
		text, comps := PairingText(t, m, codes), PairingButtons(t, m)
		hash := pairingHash(text, comps)
		switch {
		case m.MsgID == "" && m.State == TMPlayable:
			msg, err := b.sendPairing(ctx, t, m, ch, text, comps) // batch 17c: in a set thread when possible (tournament_threads.go)
			if err != nil {
				log.Printf("pairing post %d/%d: %v", t.ID, m.Key, err)
				continue
			}
			m.MsgChannel, m.MsgID, m.MsgHash, dirty = msg.ChannelID, msg.ID, hash, true
		case m.MsgID != "" && m.MsgHash != hash:
			if err := b.editPairingPost(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text,
				Components: &comps, AllowedMentions: noMentions()}, false); err != nil {
				log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
				continue
			}
			m.MsgHash, dirty = hash, true
			b.syncThread(ctx, t, m) // batch 17c: archive the set thread once decided
		}
	}
	if dirty {
		// Batch 51 (bot audit T1): saved with a fresh short context (ctx may be spent by the posts), and logged; a
		// lost message id made the next postPairings post and ping the set again.
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		if err := b.store.SaveTMatches(sctx, t.ID, ms); err != nil {
			log.Printf("pairing posts %d: save: %v", t.ID, err)
		}
	}
}

func pairingHash(text string, comps []discordgo.MessageComponent) string {
	h := sha1.Sum([]byte(text + fmt.Sprint(len(comps))))
	return hex.EncodeToString(h[:8])
}

// codeMap: Discord id -> the friend code of their first linked profile (for pairing posts).
func (b *Bot) codeMap(ctx context.Context) map[string]string {
	b.refreshCaches(ctx)
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	out := make(map[string]string, len(b.codeOf))
	for k, v := range b.codeOf {
		out[k] = v
	}
	return out
}

// cachedCodeMap is codeMap without waiting for the game server (batch 52, bot audit T1): postPairings runs under
// b.mu, where a refresh (up to 2 API calls of 10 s) held every handler. A stale cache is refreshed in the
// background; a code that is missing now is filled in by a later edit (the post's hash changes).
func (b *Bot) cachedCodeMap() map[string]string {
	b.cacheMu.Lock()
	stale := b.banned == nil || b.now().Sub(b.cacheAt) >= cacheTTL
	out := make(map[string]string, len(b.codeOf))
	for k, v := range b.codeOf {
		out[k] = v
	}
	b.cacheMu.Unlock()
	if stale && b.api != nil && b.cacheBg.CompareAndSwap(false, true) {
		go safely("cache refresh", func() {
			defer b.cacheBg.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			b.refreshCaches(ctx)
		})
	}
	return out
}

// renderTournament posts or edits the bracket message.
func (b *Bot) renderTournament(ctx context.Context, t *Tournament) {
	// Batch 100: its own time. Starting a big tournament used up the caller's 15 s on the pairing posts, and the bracket
	// was then posted empty and the player roles skipped.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	defer b.afterTournamentChange(ctx, t) // batch 17c: role, threads, event (tournament17c.go)
	t.noteSignups(b.now())
	text := b.tournamentText(ctx, t)
	comps := SignupButtons(t) // batch 17c: Sign up / Withdraw (tournament_signup.go)
	if t.SignupsOver {
		comps = withoutSignup(comps) // batch 100
	}
	if t.BracketMsg != "" {
		_, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.BracketMsg, Channel: t.BracketChannel, Content: &text,
			Components: &comps, AllowedMentions: noMentions()})
		if err == nil {
			return
		}
		// Batch 52 (bot audit T3): only a deleted post is posted again; any other error (5xx, timeout) keeps the
		// post (was: a second bracket post on any error).
		if !isNotFound(err) {
			log.Printf("bracket edit %d: %v", t.ID, err)
			return
		}
	}
	msg, err := b.sendTo(b.tChannel(t), text, comps, nil)
	if err != nil {
		log.Printf("bracket post %d: %v", t.ID, err)
		return
	}
	t.BracketChannel, t.BracketMsg = msg.ChannelID, msg.ID
	// Batch 52 (bot audit T3): saved with a fresh context and logged (a lost id made every render post again).
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	if err := b.store.SaveTournament(sctx, t); err != nil {
		log.Printf("bracket post %d: save: %v", t.ID, err)
	}
}

func (b *Bot) tournamentText(ctx context.Context, t *Tournament) string {
	t.noteSignups(b.now())
	ps, _ := b.store.Players(ctx, t.ID)
	ms, _ := b.store.TMatches(ctx, t.ID)
	names := map[string]string{}
	ids := make([]string, 0, len(ps))
	rating := map[string]float64{}
	for _, p := range ps {
		names[p.ID] = b.displayName(t.GuildID, p.ID)
		ids = append(ids, p.ID)
		rating[p.ID] = p.Rating
	}
	var st []Standing
	switch t.Format {
	case FormatSwiss:
		st = SwissStandings(ids, rating, ms)
	case FormatRoundRobin:
		st = RoundRobinStandings(ids, rating, ms)
	}
	progress := ProgressLine(t, ms) // batch 17c: tournament_export.go
	if t.State == TStateSignup || t.State == TStateCheckIn {
		progress += "\n" + ScheduleLine(t, b.startsAt(ctx, t))
	}
	text := withProgress(TournamentText(t, ms, st, names), progress)
	if t.State == TStateSignup || t.State == TStateCheckIn {
		var who []string
		for _, p := range ps {
			who = append(who, escapeName(names[p.ID]))
		}
		if len(who) == 0 {
			who = []string{"nobody yet"}
		}
		text += fmt.Sprintf("\nSigned up (%d): %s", len(ps), strings.Join(who, ", "))
		text = truncRunes(text, 1950)
	}
	return text
}

// startsAt: the start a mod gave t (zero = none).
func (b *Bot) startsAt(ctx context.Context, t *Tournament) time.Time {
	e, err := b.store.TournamentEvent(ctx, t.ID)
	if err != nil {
		return time.Time{}
	}
	return e.StartsAt
}

func (b *Bot) tBracket(i *discordgo.InteractionCreate, g *GuildConfig, pick string) {
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.pickedTournament(ctx, g, pick) // batch 17c: an older tournament by name (pickers.go)
	// Batch 52 (bot audit T14): the error answers are private (the public "thinking" answer is removed).
	if errors.Is(err, errNoSuchTournament) {
		b.replyPrivateAfterPublicDefer(i, "There's no tournament of that name here.")
		return
	}
	if err == nil && t == nil {
		t, err = b.store.LatestTournament(ctx, g.GuildID)
	}
	if err != nil || t == nil {
		b.replyPrivateAfterPublicDefer(i, "No tournaments here yet.")
		return
	}
	b.editReplyEmbed(i, b.tournamentEmbed(ctx, t)) // an embed reads better on phones than the code block (tournament_bracket.go)
}

// findTMatch: the current tournament's match by its number (#n), or the open set of a player.
func (b *Bot) activeRunning(ctx context.Context, i *discordgo.InteractionCreate, g *GuildConfig) (*Tournament, []*TMatch, bool) {
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || t.State != TStateRunning {
		b.editReply(i, "There's no running tournament here.")
		return nil, nil, false
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the bracket.")
		return nil, nil, false
	}
	return t, ms, true
}

// tForfeit: /mod tournament forfeit asks first (batch 55, U5): "Remove Nate from Winter Cup?" with Remove Nate and
// Keep Nate; tForfeitDo runs it.
func (b *Bot) tForfeit(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	player := optPlayerID(opts, "player") // batch 17c: the player picker sends the Discord id
	ctx, cancel := b.ctx()
	defer cancel()
	t, _, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	if player == "" {
		b.editReply(i, "Pick the player from the list.")
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the tournament. Try again.")
		return
	}
	if msg := forfeitRefusal(ps, i.Member.User.ID, player); msg != "" {
		b.editReply(i, msg)
		return
	}
	mod, name := i.Member.User.ID, b.quickName(g.GuildID, player)
	b.editReplyComps(i, fmt.Sprintf("**Remove %s from %s?** Their open sets are lost and they're out of the tournament.",
		mention(player), escapeName(t.Name)),
		confirmRow(label("Remove "+name), discordgo.DangerButton, fmt.Sprintf("%stf:%d:%s:%s", b17Prefix, t.ID, player, mod),
			label("Keep "+name), b17Prefix+"tk:"+mod))
}

// forfeitRefusal: why mod can't forfeit player out of a tournament with players ps ("" = they can).
func forfeitRefusal(ps []TPlayer, mod, player string) string {
	// A mod who still plays in this tournament doesn't forfeit others (that decides their sets); /tournament leave
	// is for themselves (batch 16, owner).
	if playingIn(ps, mod) {
		return "You play in this tournament, so another mod has to remove players. (Use `/tournament leave` to leave it yourself.)"
	}
	for _, p := range ps {
		if p.ID == player {
			if p.Dropped {
				return mention(player) + " is already out of this tournament."
			}
			return ""
		}
	}
	return mention(player) + " isn't in this tournament."
}

// tForfeitDo: the forfeit after the mod selected Remove on the prompt.
func (b *Bot) tForfeitDo(i *discordgo.InteractionCreate, g *GuildConfig, tid int64, player string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, _, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	if t.ID != tid {
		b.editReply(i, ChangedMeanwhileText)
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the tournament. Try again.")
		return
	}
	if msg := forfeitRefusal(ps, i.Member.User.ID, player); msg != "" {
		b.editReply(i, msg)
		return
	}
	for k := range ps {
		if ps[k].ID == player {
			ps[k].Dropped = true
		}
	}
	if err := b.store.SavePlayers(ctx, t.ID, ps); err != nil { // Batch 52 (bot audit T11): was `_ =`
		log.Printf("tournament %d forfeit: %v", t.ID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	log.Printf("tournament %d: mod %s forfeited %s", t.ID, i.Member.User.ID, player)
	b.advance(ctx, t)
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActTournament}, fmt.Sprintf("%s removed %s from **%s** (they lose their remaining sets).", mention(i.Member.User.ID), mention(player), escapeName(t.Name)))
	b.editReply(i, mention(player)+" is out of **"+escapeName(t.Name)+"** and loses their remaining sets.")
}

func (b *Bot) tSetResult(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	n, aw, bw := int(optInt(opts, "match")), int(optInt(opts, "a_wins")), int(optInt(opts, "b_wins"))
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t := b.correctable(ctx, g.GuildID)
	if t == nil || t.State != TStateRunning && !b.reopenFinished(ctx, t) {
		b.editReply(i, "There's no running tournament here. Results can also be set for 24 hours after the end.")
		return
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		b.editReply(i, "Couldn't read the bracket.")
		return
	}
	b.editReply(i, b.applySetResult(ctx, g, i.Member.User.ID, t, ms, n, aw, bw))
}

// applySetResult: set-result's checks and change for set n (#n) of the running tournament t by mod; returns the
// answer for the mod. Caller holds b.mu. (Batch 17c: shared with the mod dashboard's buttons, mod_dashboard.go.)
func (b *Bot) applySetResult(ctx context.Context, g *GuildConfig, mod string, t *Tournament, ms []*TMatch, n, aw, bw int) string {
	if n < 1 || n > len(ms) {
		return "There's no set #" + strconv.Itoa(n) + "."
	}
	m := ms[n-1]
	if PlayedIn(mod, m.A, m.B) {
		return OwnMatchText
	}
	if m.State == TMWaiting || m.A == ByeID || m.B == ByeID || m.NotNeeded {
		return "Set #" + strconv.Itoa(n) + " isn't playable (its players aren't known yet, or it's a bye)."
	}
	if !ValidSetScore(t.BestOf, aw, bw) {
		return fmt.Sprintf("That isn't a best of %d result: the winner needs exactly %d wins and the other player fewer.", t.BestOf, Need(t.BestOf))
	}
	if m.State == TMDone {
		hs := b.setsWithSessions(ctx, t.ID)
		played := func(k int) bool { return hs[k] }
		if ok, _ := CanRollback(ms, m.Key, t.Format == FormatSwiss, played); !ok {
			return "Nothing was changed. " + RollbackHelp(ms, m.Key, t.Format == FormatSwiss, played)
		}
		b.markChanged(Rollback(ms, m.Key))
	}
	SetResult(m, aw, bw, "mod:"+mod)
	// Batch 144: with the tournament, which may be running again for this correction (as in onTournamentSession).
	if err := b.store.SaveTournamentAndTMatches(ctx, t, ms); err != nil {
		log.Printf("tournament %d: save set %d: %v", t.ID, n, err)
		return "Couldn't save that. Try again."
	}
	log.Printf("tournament %d: mod %s set match %d to %d-%d", t.ID, mod, n, aw, bw)
	b.advance(ctx, t)
	b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTournament}, fmt.Sprintf("%s set **%s** set %d to %s %d–%d %s.", mention(mod), escapeName(t.Name), n, mention(m.A), aw, bw, mention(m.B)))
	return fmt.Sprintf("Set #%d is now %s %d–%d %s.", n, mention(m.A), aw, bw, mention(m.B))
}

// keyList: "#3, #5".
func keyList(keys []int) string {
	var out []string
	for _, k := range keys {
		out = append(out, "#"+strconv.Itoa(k+1))
	}
	return strings.Join(out, ", ")
}

// markChanged edits pairing posts of sets that were reset by a correction (no pings).
func (b *Bot) markChanged(refs []PostRef) {
	for _, r := range refs {
		text := iconPrefix("ui_restore") + "This pairing changed after a result correction; see the new pairing post."
		empty := []discordgo.MessageComponent{}
		_ = b.editPairingPost(&discordgo.MessageEdit{ID: r.ID, Channel: r.Channel, Content: &text, Components: &empty,
			AllowedMentions: noMentions()}, true) // batch 17c: an archived set thread is reopened for the edit
		b.closeStaleThread(r.Channel)
	}
}

// setsWithSessions: the set keys of tournament tid with a battle session attached (not voided/expired/skipped).
func (b *Bot) setsWithSessions(ctx context.Context, tid int64) map[int]bool {
	out := map[int]bool{}
	ms, err := b.store.queryMatches(ctx, `WHERE t_id = $1 AND state IN ('pending', 'waiting', 'disputed', 'final')`, tid)
	if err != nil {
		return out
	}
	for _, m := range ms {
		out[m.TKey] = true
	}
	return out
}

// SetResult decides set m with aw/bw battle wins (first-listed / second-listed player).
func SetResult(m *TMatch, aw, bw int, by string) {
	m.AWins, m.BWins, m.State, m.DecidedBy, m.Forfeit = aw, bw, TMDone, by, false
	m.Winner, m.Loser = m.A, m.B
	if bw > aw {
		m.Winner, m.Loser = m.B, m.A
	}
}

func (b *Bot) tNextRound(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, ms, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	b.editReply(i, b.nextRoundLocked(ctx, g, i.Member.User.ID, t, ms))
}

// NextRoundOpen: the open sets of tournament t's current round ("#3, #5"; "" = none), or the refusal for a
// double elimination.
func NextRoundOpen(t *Tournament, ms []*TMatch) (open, refusal string) {
	if t.Format != FormatSwiss && t.Format != FormatRoundRobin {
		return "", "Only Swiss and round robin tournaments have rounds to start; the bracket moves on by itself."
	}
	var keys []string
	for _, m := range ms {
		if (m.Round == t.Round || t.Format == FormatRoundRobin && m.Round < t.Round) && m.State != TMDone {
			keys = append(keys, "#"+strconv.Itoa(m.Key+1))
		}
	}
	return strings.Join(keys, ", "), ""
}

// nextRoundLocked: next-round's checks and change for mod (the command, and the tournament card's Next round:
// tourn59.go); the answer. Caller holds b.mu. Batch 59: logged (modAct).
func (b *Bot) nextRoundLocked(ctx context.Context, g *GuildConfig, mod string, t *Tournament, ms []*TMatch) string {
	open, refusal := NextRoundOpen(t, ms)
	if refusal != "" {
		return refusal
	}
	if open != "" {
		return "Round " + strconv.Itoa(t.Round) + " still has open sets: " + open + ". Decide them first (Mod tools → **Tournament**, or `/mod tournament set-result`)."
	}
	b.advance(ctx, t)
	// Batch 53 (wording audit M59): which of the two happened.
	if nt, err := b.store.Tournament(ctx, t.ID); err == nil && nt.State == TStateFinished {
		b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTournament, Target: strconv.FormatInt(t.ID, 10)},
			fmt.Sprintf("%s finished **%s** (that was the last round).", mention(mod), escapeName(t.Name)))
		return "Done: that was the last round, so the tournament is finished."
	} else if err == nil && nt.Round != t.Round {
		b.modAct(ctx, false, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTournament, Target: strconv.FormatInt(t.ID, 10)},
			fmt.Sprintf("%s posted round %d of **%s**.", mention(mod), nt.Round, escapeName(t.Name)))
		return "Done: round " + strconv.Itoa(nt.Round) + " is posted."
	}
	return "Done: next round posted (or the tournament finished)."
}

// tCancel: /mod tournament cancel asks first (batch 55, U5; audit M47): "Cancel Winter Cup? … This can't be undone."
// with Yes, cancel tournament and Keep it; tCancelDo runs it.
func (b *Bot) tCancel(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil {
		b.editReply(i, "There's no tournament to cancel.")
		return
	}
	ps, _ := b.store.Players(ctx, t.ID)
	mod := i.Member.User.ID
	b.editReplyComps(i, CancelPromptText(t, len(ps)), confirmRow("Yes, cancel tournament", discordgo.DangerButton,
		fmt.Sprintf("%stc:%d:%s", b17Prefix, t.ID, mod), "Keep it", b17Prefix+"tk:"+mod))
}

// tCancelDo: the cancel after the mod selected Yes on the prompt (tournament tid).
func (b *Bot) tCancelDo(i *discordgo.InteractionCreate, g *GuildConfig, tid int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || t.ID != tid {
		b.editReply(i, "There's no tournament to cancel.")
		return
	}
	t.State, t.FinishedAt = TStateCancelled, b.now()
	if err := b.store.SaveTournament(ctx, t); err != nil { // Batch 52 (bot audit T11): was `_ =`
		log.Printf("tournament %d cancel: %v", t.ID, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	b.closeCancelled(ctx, t) // batch 52 (bot audit T13)
	b.dropCancelledChampion(ctx, t)
	log.Printf("tournament %d cancelled by %s", t.ID, i.Member.User.ID)
	b.modAct(ctx, false, ModAction{Mod: i.Member.User.ID, Guild: g.GuildID, Kind: ActTournament}, fmt.Sprintf("%s cancelled **%s**.", mention(i.Member.User.ID), escapeName(t.Name)))
	b.renderTournament(ctx, t)
	b.editReply(i, "**"+escapeName(t.Name)+"** cancelled.")
}

// finishTournament: champion role (it moves to the new champion), announcement. advance has saved the state.
func (b *Bot) finishTournament(ctx context.Context, t *Tournament, champion string) {
	log.Printf("tournament %d finished: champion %s", t.ID, champion)
	b.giveChampionRole(ctx, t.GuildID, champion)
	_, _ = b.sendTo(b.tChannel(t), iconPrefix("ui_trophy")+fmt.Sprintf("%s wins **%s**! Congratulations!", mention(champion), escapeName(t.Name)), nil, []string{champion})
}

// finishedAs: the result of a finished tournament that is being worked out again (batch 100).
type finishedAs struct {
	champion string
	at       time.Time
}

const finishPrefix = "tournament_finish:"

func finishKey(tid int64) string { return finishPrefix + strconv.FormatInt(tid, 10) }

// firstFinish: the end t already had, with the champion it had last (nil: it never finished). In the database, because a
// set that is opened again can be decided hours later.
func (b *Bot) firstFinish(ctx context.Context, tid int64) *finishedAs {
	v, err := b.store.Meta(ctx, finishKey(tid))
	at, champion, ok := strings.Cut(v, "|")
	if err != nil || !ok {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil
	}
	return &finishedAs{champion: champion, at: t}
}

func (b *Bot) saveFinish(ctx context.Context, t *Tournament) error {
	return b.store.SetMeta(ctx, finishKey(t.ID), t.FinishedAt.UTC().Format(time.RFC3339Nano)+"|"+t.Champion)
}

// ChampionLock (owner 2026-12-22): how long after its end a tournament's results, the champion included, still follow a
// corrected or cancelled match. After that they stay.
const ChampionLock = 24 * time.Hour

// canReopen: t finished less than ChampionLock ago and the server has no other tournament now.
func (b *Bot) canReopen(ctx context.Context, t *Tournament) bool {
	if t == nil || t.State != TStateFinished || t.FinishedAt.IsZero() || b.now().Sub(t.FinishedAt) >= ChampionLock {
		return false
	}
	other, err := b.store.ActiveTournament(ctx, t.GuildID)
	return err == nil && other == nil
}

// correctable: the tournament of guildID whose set results a mod can set now: the running one, or (batch 144) one that finished
// less than ChampionLock ago, still as finished. nil: there is none.
func (b *Bot) correctable(ctx context.Context, guildID string) *Tournament {
	t, err := b.store.ActiveTournament(ctx, guildID)
	if err != nil || t != nil && t.State != TStateRunning {
		return nil
	}
	if t != nil {
		return t
	}
	if t, err = b.store.LatestTournament(ctx, guildID); err != nil || !b.canReopen(ctx, t) {
		return nil
	}
	return t
}

// reopenFinished makes a tournament that finished less than ChampionLock ago take a correction like a running one.
// false: it stays as it is (too old, or the server already has another tournament).
func (b *Bot) reopenFinished(ctx context.Context, t *Tournament) bool {
	if !b.canReopen(ctx, t) {
		return false
	}
	if b.firstFinish(ctx, t.ID) == nil { // it ended before its end was saved: a set opened now may be decided hours later
		if err := b.saveFinish(ctx, t); err != nil {
			log.Printf("tournament %d: save its end: %v", t.ID, err)
		}
	}
	t.reopened = &finishedAs{champion: t.Champion, at: t.FinishedAt}
	t.State, t.Champion, t.FinishedAt = TStateRunning, "", time.Time{}
	return true
}

// dropChampionBadge takes the "Tournament champion" badge from id unless a finished tournament still has them as its champion
// (batch 144: badges are only ever added otherwise).
func (b *Bot) dropChampionBadge(ctx context.Context, id string) {
	if id == "" {
		return
	}
	if _, err := b.store.pool.Exec(ctx, `DELETE FROM achievements WHERE discord_id = $1 AND badge = $2
		AND NOT EXISTS (SELECT 1 FROM tournaments WHERE champion = $1 AND state = $3)`, id, BadgeChampion, TStateFinished); err != nil {
		log.Printf("champion badge of a corrected tournament: %v", err)
	}
}

// dropCancelledChampion: t was reopened by a correction and then cancelled: its champion has the role and the badge no more.
func (b *Bot) dropCancelledChampion(ctx context.Context, t *Tournament) {
	fin := b.firstFinish(ctx, t.ID)
	if fin == nil || fin.champion == "" {
		return
	}
	b.dropChampionBadge(ctx, fin.champion)
	gs := b.guildSettings(t.GuildID)
	if gs.ChampionHolder != fin.champion || gs.ChampionRole == "" {
		return
	}
	newer, err := b.store.tournamentsWhere(ctx, `WHERE guild_id = $1 AND state = $2 AND id <> $3 AND champion = $4 AND finished_at > $5`, t.GuildID, TStateFinished, t.ID, fin.champion, fin.at)
	if err != nil || len(newer) > 0 {
		return // the role is from a newer tournament
	}
	if err := b.s.GuildMemberRoleRemove(t.GuildID, fin.champion, gs.ChampionRole); err != nil {
		log.Printf("remove champion role: %v", err)
	}
	_ = b.store.SetChampion(ctx, t.GuildID, gs.ChampionRole, "")
	b.reloadGuilds(ctx)
}

// correctChampion: a corrected match gave t another champion: the role moves and the channel is told.
func (b *Bot) correctChampion(ctx context.Context, t *Tournament, before string) {
	log.Printf("tournament %d corrected: champion %s, was %s", t.ID, t.Champion, before)
	// The role is the newest champion's: a newer tournament may have finished meanwhile.
	newer, err := b.store.tournamentsWhere(ctx, `WHERE guild_id = $1 AND state = $2 AND id <> $3 AND finished_at > $4`, t.GuildID, TStateFinished, t.ID, t.FinishedAt)
	if err != nil {
		log.Printf("tournament %d corrected: newer tournaments: %v", t.ID, err)
	} else if len(newer) == 0 {
		b.giveChampionRole(ctx, t.GuildID, t.Champion)
	}
	b.dropChampionBadge(ctx, before)
	_, _ = b.sendTo(b.tChannel(t), iconPrefix("ui_trophy")+fmt.Sprintf("Correction: a match of **%s** was fixed, so %s is the champion.", escapeName(t.Name), mention(t.Champion)), nil, []string{t.Champion})
	b.modLog(ctx, t.GuildID, fmt.Sprintf("**%s**: the champion changed from %s to %s after a match was corrected.", escapeName(t.Name), mention(before), mention(t.Champion)))
}

// giveChampionRole creates the "FFC Champion" role if needed (below the bot's role), takes it from the previous
// holder and gives it to the new champion.
func (b *Bot) giveChampionRole(ctx context.Context, guildID, champion string) {
	gs := b.guildSettings(guildID)
	role := gs.ChampionRole
	if role != "" {
		if roles, err := b.s.GuildRoles(guildID); err == nil {
			found := false
			for _, r := range roles {
				if r.ID == role {
					found = true
				}
			}
			if !found {
				role = ""
			}
		}
	}
	if role == "" {
		hoist, mentionable, none := true, false, int64(0) // permissions left out would be those of @everyone
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: ChampionRoleName, Hoist: &hoist, Mentionable: &mentionable, Permissions: &none})
		if err != nil {
			log.Printf("champion role in %s: %v", guildID, err)
			return
		}
		role = r.ID
	}
	if gs.ChampionHolder != "" && gs.ChampionHolder != champion {
		if err := b.s.GuildMemberRoleRemove(guildID, gs.ChampionHolder, role); err != nil {
			log.Printf("remove champion role: %v", err)
		}
	}
	if err := b.s.GuildMemberRoleAdd(guildID, champion, role); err != nil {
		log.Printf("give champion role: %v", err)
	}
	_ = b.store.SetChampion(ctx, guildID, role, champion)
	b.reloadGuilds(ctx)
}

// ---------------------------------------------------------------- sessions and the bracket

// FindSetForPair: the open set between a and b (either order) that a session starting at `at` counts for: playable
// and opened before the session started. Several sessions can count for one set (one may still be pending while the
// next is played); the set's score is recomputed from all its final sessions in order (RecomputeSet).
func FindSetForPair(ms []*TMatch, a, b string, at time.Time) *TMatch {
	for _, m := range ms {
		if m.State != TMPlayable || m.A == ByeID || m.B == ByeID {
			continue
		}
		if !((m.A == a && m.B == b) || (m.A == b && m.B == a)) {
			continue
		}
		if !m.PlayableAt.IsZero() && at.Before(m.PlayableAt) {
			continue
		}
		return m
	}
	return nil
}

// DeadlineAction: what to do with an open set at now: "a"/"b" = that player advances (the only one who pressed
// Ready, with nothing played), "flag" = tell the mods, "" = nothing yet (no deadline, not passed, a session still being reported (busy),
// already flagged).
func DeadlineAction(m *TMatch, now time.Time, busy bool) string {
	if m.State != TMPlayable || m.Deadline.IsZero() || now.Before(m.Deadline) || busy || m.Flagged {
		return ""
	}
	if m.SessionID != 0 || m.AWins+m.BWins > 0 {
		return "flag" // they have played: Ready says nothing about who is ahead (batch 168)
	}
	switch {
	case m.ReadyA && !m.ReadyB:
		return ClaimA
	case m.ReadyB && !m.ReadyA:
		return ClaimB
	}
	return "flag"
}

// ReminderStep: which deadline reminder a playable set should show now: 2 = 1 h left, 1 = half the time left,
// 0 = none yet. The pairing post is edited (no pings) when it changes.
func ReminderStep(m *TMatch, now time.Time) int {
	if m.State != TMPlayable || m.Deadline.IsZero() || !now.Before(m.Deadline) {
		return 0
	}
	if m.Deadline.Sub(now) <= time.Hour {
		return 2
	}
	if !m.PlayableAt.IsZero() && now.Sub(m.PlayableAt) >= m.Deadline.Sub(m.PlayableAt)/2 {
		return 1
	}
	return 0
}

// tournamentForSession attaches a new battle session to the open set between its players, if any. label is the
// tournament line for the battle post ("" when it isn't a tournament set).
func (b *Bot) tournamentForSession(ctx context.Context, m *Match) string {
	ts, err := b.store.RunningTournaments(ctx)
	if err != nil {
		return ""
	}
	for _, t := range ts {
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			continue
		}
		set := FindSetForPair(ms, m.A, m.B, m.StartedAt)
		if set == nil {
			continue
		}
		set.SessionID = m.ID
		if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
			return ""
		}
		if err := b.store.SetMatchTournament(ctx, m.ID, t.ID, set.Key, t.Rated); err != nil {
			return ""
		}
		m.TID, m.TKey, m.TRated = t.ID, set.Key, t.Rated
		return MatchLabel(t, set, b.serverName(t.GuildID))
	}
	return ""
}

// tournamentLabel: the tournament line for a session already attached to a set.
func (b *Bot) tournamentLabel(ctx context.Context, m *Match) string {
	if m.TID == 0 {
		return ""
	}
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil {
		return ""
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil || m.TKey >= len(ms) {
		return ""
	}
	return MatchLabel(t, ms[m.TKey], b.serverName(t.GuildID))
}

// onTournamentSession: a session attached to a set changed state. The set's score is recomputed from all its final
// sessions (RecomputeSet). A set decided by play whose result changes (a void, or a mod's score change) is corrected
// when no later set depends on it yet (CanRollback); otherwise the mods are told. Sets decided by a mod or a forfeit
// are left alone.
//
// byMod: a mod corrected, cancelled, settled or restored it. Only that reaches a tournament that has finished (batch 100):
// a report that comes in late doesn't change a champion, the mods get a note.
func (b *Bot) onTournamentSession(ctx context.Context, m *Match, byMod bool) {
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil || t.State != TStateRunning && !b.reopenFinished(ctx, t) {
		return
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil || m.TKey < 0 || m.TKey >= len(ms) {
		return
	}
	set := ms[m.TKey]
	if set.State == TMDone && set.DecidedBy != "play" {
		return
	}
	sessions, err := b.store.SetSessions(ctx, t.ID, set.Key)
	if err != nil {
		return
	}
	var ss []SetSession
	games, playS := 0, 0 // batch 38: for the set-done event
	for _, x := range sessions {
		if x.Report.State != StateFinal && !x.Report.Contested() {
			continue
		}
		out := x.Report.Outcome
		if x.Report.Contested() { // batch 177: it counts until a mod decides
			out = x.Report.ClaimA
		}
		if sc, ok := ParseClaim(out); ok {
			ss = append(ss, SetSession{ID: x.ID, A: x.A, Score: sc})
			games, playS = games+sc.Total(), playS+x.DurationS
		}
	}
	decided := false
	aw, bw, winner, tie, _ := RecomputeSet(t.BestOf, set.A, ss)
	if t.reopened != nil && !byMod {
		if cur := (map[bool]string{true: ClaimA, false: ClaimB})[set.Winner == set.A]; winner != cur {
			b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_warn")+fmt.Sprintf("**%s** set %d (%s vs %s): a result came in after the tournament ended. With it the set would be %d–%d. Nothing was changed; fix the match (Mod tools → **Fix a score**) if it should count.",
				escapeName(t.Name), set.Key+1, mention(set.A), mention(set.B), aw, bw))
		}
		return
	}
	set.SessionID = m.ID
	var notes []string
	modNote := ""
	if set.State == TMDone {
		curWinner := ClaimA
		if set.Winner == set.B {
			curWinner = ClaimB
		}
		switch {
		case winner == curWinner:
			set.AWins, set.BWins = aw, bw // same result, corrected score
		default:
			hs := b.setsWithSessions(ctx, t.ID)
			played := func(k int) bool { return k != set.Key && hs[k] }
			if ok, _ := CanRollback(ms, set.Key, t.Format == FormatSwiss, played); !ok {
				modNote = iconPrefix("ui_warn") + fmt.Sprintf("**%s** set %d (%s vs %s): one of its matches changed after the set was decided. It would now be %d–%d, but the set stays as it was. %s",
					escapeName(t.Name), set.Key+1, mention(set.A), mention(set.B), aw, bw, RollbackHelp(ms, set.Key, t.Format == FormatSwiss, played))
				break
			}
			b.markChanged(Rollback(ms, set.Key))
			if winner != "" {
				SetResult(set, aw, bw, "play")
			} else {
				Reopen(set, b.now(), t.RoundHours)
				set.AWins, set.BWins = aw, bw
				open := fmt.Sprintf("**%s** set %d: a mod changed a match. The set is open again at %d–%d.", escapeName(t.Name), set.Key+1, aw, bw)
				if tie { // Batch 52 (bot audit T6): a reopened set that is tied is flagged to the mods, as below
					set.TieFlagged = true
					modNote = tieModNote(t, set)
				}
				notes = append(notes, iconPrefix("ui_restore")+open+" "+SetGoal(t.BestOf, aw, bw))
			}
			b.modLog(ctx, t.GuildID, fmt.Sprintf("**%s** set %d was updated after one of its matches changed: %s %d–%d %s.",
				escapeName(t.Name), set.Key+1, mention(set.A), aw, bw, mention(set.B)))
		}
	} else {
		prevA, prevB := set.AWins, set.BWins
		set.AWins, set.BWins = aw, bw
		switch {
		case winner != "":
			SetResult(set, aw, bw, "play")
			decided = true
		case tie && !set.TieFlagged:
			set.TieFlagged = true
			modNote = tieModNote(t, set)
			notes = append(notes, fmt.Sprintf("Set %d: %s vs %s is tied %d–%d. Play on: %s",
				set.Key+1, mention(set.A), mention(set.B), aw, bw, lowerFirst(SetGoal(t.BestOf, aw, bw))))
		case (aw != prevA || bw != prevB) && aw+bw > 0:
			notes = append(notes, fmt.Sprintf("Set %d: %s vs %s is %d–%d. %s Keep playing: your next match counts too.",
				set.Key+1, mention(set.A), mention(set.B), aw, bw, SetGoal(t.BestOf, aw, bw)))
		}
	}
	// Batch 100: the tournament too: one that is worked out again is running from here, so a failure in advance leaves
	// something the tick picks up (stalled), not a finished tournament with other sets.
	if err := b.store.SaveTournamentAndTMatches(ctx, t, ms); err != nil {
		return
	}
	if decided { // batch 38: a set decided by play (games, sessions, seconds played, minutes since it opened)
		d := map[string]any{"tournament": t.ID, "set": set.Key, "games": games, "sessions": len(ss), "play_s": playS}
		if !set.PlayableAt.IsZero() {
			d["open_min"] = waitMinutes(set.PlayableAt, b.now())
		}
		b.eventData(ctx, EventTSetDone, 0, t.GuildID, d)
	}
	for _, n := range notes {
		_, _ = b.sendTo(b.setChannel(ctx, t, set), n, nil, []string{set.A, set.B}) // batch 17c: the set's thread while open
	}
	if modNote != "" {
		b.modQueueNote(ctx, t.GuildID, modNote)
	}
	b.advance(ctx, t)
}

// tieModNote: what the mods hear of a tied set.
func tieModNote(t *Tournament, m *TMatch) string {
	return fmt.Sprintf("**%s** set %d (%s vs %s) is tied %d–%d. The players were asked to play on; you can also decide it with `/mod tournament manage`.",
		escapeName(t.Name), m.Key+1, mention(m.A), mention(m.B), m.AWins, m.BWins)
}

// modQueueNote posts to a server's mod queue and the mod log (once when they are the same channel).
func (b *Bot) modQueueNote(ctx context.Context, guildID, text string) {
	if g := b.guild(guildID); g != nil && g.ModQueueChannel != "" && g.ModQueueChannel != g.LogChannel {
		_, _ = b.sendTo(g.ModQueueChannel, text, nil, nil)
	}
	b.modLog(ctx, guildID, text)
}

// openSets: set keys of tournament tid with a session still being reported (pending, waiting or disputed).
func (b *Bot) openSets(ctx context.Context, tid int64) map[int]bool {
	out := map[int]bool{}
	ms, err := b.store.queryMatches(ctx, `WHERE t_id = $1 AND state IN ('pending', 'waiting', 'disputed')`, tid)
	if err != nil {
		return out
	}
	for _, m := range ms {
		out[m.TKey] = true
	}
	return out
}

// signupsClosed (batch 100; owner: remind the mods, no automatic start): one mod-queue note per tournament when its
// sign-up deadline passes, and the post loses its Sign up button.
func (b *Bot) signupsClosed(ctx context.Context) {
	ts, err := b.store.tournamentsIn(ctx, TStateSignup)
	if err != nil {
		return
	}
	for _, t := range ts {
		if t.SignupDeadline.IsZero() || !b.now().After(t.SignupDeadline) {
			continue
		}
		key, at := fmt.Sprintf("signups_closed:%d", t.ID), strconv.FormatInt(t.SignupDeadline.Unix(), 10)
		if v, err := b.store.Meta(ctx, key); err != nil || v == at {
			continue
		}
		if err := b.store.SetMeta(ctx, key, at); err != nil {
			continue
		}
		n := 0
		if ps, err := b.store.Players(ctx, t.ID); err == nil {
			n = len(ps)
		}
		b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_timer")+fmt.Sprintf("Sign-ups for **%s** have closed with %s. Start it with `/mod tournament manage`.", escapeName(t.Name), plural(n, "player", "players")))
		b.renderTournament(ctx, t)
	}
}

// tournamentTick: deadline reminders (no-ping edits of the pairing post) and deadlines of open sets.
func (b *Bot) tournamentTick(ctx context.Context) {
	b.signupsClosed(ctx)
	ts, err := b.store.RunningTournaments(ctx)
	if err != nil {
		return
	}
	now := b.now()
	for _, t := range ts {
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			continue
		}
		if len(ms) > 0 && !slices.ContainsFunc(ms, func(m *TMatch) bool { return m.State != TMDone && !m.NotNeeded }) {
			b.advance(ctx, t) // batch 100: every set is decided but the end wasn't saved
			continue
		}
		busy := b.openSets(ctx, t.ID)
		changed, remind := false, false
		for _, m := range ms {
			switch ReminderStep(m, now) {
			case 2:
				if !m.RemindHour {
					m.RemindHalf, m.RemindHour, remind = true, true, true
				}
			case 1:
				if !m.RemindHalf {
					m.RemindHalf, remind = true, true
				}
			}
			if b.noShow(ctx, t, m, now, busy[m.Key]) {
				changed = true
				continue
			}
			switch act := DeadlineAction(m, now, busy[m.Key]); act {
			case ClaimA, ClaimB:
				w, l := m.A, m.B
				if act == ClaimB {
					w, l = m.B, m.A
				}
				m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, "deadline"
				changed = true
				b.modLog(ctx, t.GuildID, iconPrefix("ui_timer")+fmt.Sprintf("**%s** set %d: %s wins the set (time ran out and only they selected Ready).", escapeName(t.Name), m.Key+1, mention(w)))
			case "flag":
				m.Flagged, changed = true, true
				b.modQueueNote(ctx, t.GuildID, iconPrefix("ui_timer")+fmt.Sprintf("**%s** set %d (%s): %s vs %s ran out of time. Decide it or give it more time with `/mod tournament manage`.",
					escapeName(t.Name), m.Key+1, RoundLabel(m), mention(m.A), mention(m.B)))
			}
		}
		switch {
		case changed:
			if err := b.store.SaveTMatches(ctx, t.ID, ms); err == nil {
				b.advance(ctx, t)
			}
		case remind:
			if err := b.store.SaveTMatches(ctx, t.ID, ms); err == nil {
				b.postPairings(ctx, t, ms)
			}
		}
	}
}

// onReadyButton: a player says they're ready to play their set. Acknowledged first (Discord's 3 s), then the change.
func (b *Bot) onReadyButton(i *discordgo.InteractionCreate, customID string) {
	parts := strings.Split(customID, ":")
	if len(parts) != 3 {
		return
	}
	tid, err1 := strconv.ParseInt(parts[1], 10, 64)
	key, err2 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil {
		return
	}
	b.ackUpdate(i)
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := b.ctx() // Batch 51 (bot audit T1): after b.mu, so the wait for the lock doesn't use it up
	defer cancel()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil {
		b.followup(i, "Couldn't load the tournament. Try again.")
		return
	}
	if t.State != TStateRunning { // batch 36 (red team): no Ready on a cancelled or finished tournament (its threads stay archived)
		b.followup(i, "This tournament is over: nothing to get ready for.")
		return
	}
	ms, err := b.store.TMatches(ctx, tid)
	if err != nil || key < 0 || key >= len(ms) {
		b.followup(i, "Couldn't load the set. Try again.")
		return
	}
	m, user := ms[key], i.Member.User.ID
	switch {
	case m.State != TMPlayable:
		b.followup(i, "This set is already decided.")
		return
	case user == m.A:
		m.ReadyA = true
	case user == m.B:
		m.ReadyB = true
	default:
		b.followup(i, "This isn't your set.")
		return
	}
	if err := b.store.SaveTMatches(ctx, tid, ms); err != nil {
		b.followup(i, "Couldn't save that. Try again.")
		return
	}
	b.postPairings(ctx, t, ms)
}

// serverName: a server's name from the gateway state ("" when unknown).
func (b *Bot) serverName(guildID string) string {
	if b.s == nil || b.s.State == nil {
		return ""
	}
	if g, err := b.s.State.Guild(guildID); err == nil && g != nil {
		return g.Name
	}
	return ""
}
