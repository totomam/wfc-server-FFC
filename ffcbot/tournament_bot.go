package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	mrand "math/rand"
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
	Name: "tournament", Description: "Tournaments: join, leave, drop out, see the bracket",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "join", Description: "Join this server's open tournament"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "leave", Description: "Leave before it starts"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "drop", Description: "Drop out (after the start you forfeit your remaining sets)"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "bracket", Description: "Show the bracket / standings"},
	},
}

var tournamentAdminCommand = &discordgo.ApplicationCommand{
	Name: "tournament-admin", Description: "This server's mods: run a tournament", DefaultMemberPermissions: &permModOnly,
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "create", Description: "Create a tournament (sign-ups open)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "Tournament name", Required: true, MaxLength: 60},
				{Type: discordgo.ApplicationCommandOptionString, Name: "format", Description: "Format", Required: true, Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Double elimination", Value: FormatDoubleElim}, {Name: "Swiss", Value: FormatSwiss},
					{Name: "Round robin", Value: FormatRoundRobin}}},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "best_of", Description: "Battles per set", Required: true, Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Best of 1", Value: 1}, {Name: "Best of 3", Value: 3}, {Name: "Best of 5", Value: 5}}},
				{Type: discordgo.ApplicationCommandOptionString, Name: "signup_deadline", Description: "Sign-ups close at YYYY-MM-DD HH:MM (Eastern)"},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "round_hours", Description: "Hours to play each set (0 = no deadline)", MinValue: ptrF(0), MaxValue: 720},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "swiss_rounds", Description: "Swiss rounds (default: enough for a clear winner)", MinValue: ptrF(1), MaxValue: 15},
				{Type: discordgo.ApplicationCommandOptionString, Name: "seeding", Description: "Seeding", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "By Elo", Value: "elo"}, {Name: "Random", Value: "random"}}},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "bracket_reset", Description: "Double elimination: replay the grand final if the losers-bracket player wins it"},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "check_in_minutes", Description: "Check-in before the start (0 = none)", MinValue: ptrF(0), MaxValue: 1440},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "noshow_minutes", Description: "Minutes to press Ready once a set opens; a no-show loses to a ready opponent (0 = off)", MinValue: ptrF(0), MaxValue: 1440},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "start", Description: "Close sign-ups, seed and post the bracket"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "forfeit", Description: "A player forfeits (drops out)",
			Options: []*discordgo.ApplicationCommandOption{{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "The player", Required: true}}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "set-result", Description: "Set or correct a set's result",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Match number (#n on the bracket)", Required: true, MinValue: ptrF(1)},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battle wins of the first-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battle wins of the second-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "next-round", Description: "Swiss and round robin: start the next round"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "cancel", Description: "Cancel the tournament"},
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
	mod := map[string]bool{"create": true, "start": true, "forfeit": true, "set-result": true, "next-round": true, "cancel": true}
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
		b.tBracket(i, g)
	case "forfeit":
		b.tForfeit(i, g, opts)
	case "set-result":
		b.tSetResult(i, g, opts)
	case "next-round":
		b.tNextRound(i, g)
	case "cancel":
		b.tCancel(i, g)
	}
}

func (b *Bot) zone() *time.Location {
	if r := b.cfg().SeasonRule(); r.Loc != nil {
		return r.Loc
	}
	return time.UTC
}

func (b *Bot) tCreate(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	t := &Tournament{GuildID: g.GuildID, Name: optString(opts, "name"), Format: optString(opts, "format"), BestOf: int(optInt(opts, "best_of")),
		Seeding: optString(opts, "seeding"), RoundHours: int(optInt(opts, "round_hours")), SwissRounds: int(optInt(opts, "swiss_rounds")),
		CreatedBy: i.Member.User.ID}
	t.Rated = false // owner 2026-12-09: no tournament gives Elo (and so no match XP); results still show in brackets
	t.BracketReset, _ = optBool(opts, "bracket_reset")
	t.CheckInMinutes = int(optInt(opts, "check_in_minutes"))
	t.NoShowMinutes = int(optInt(opts, "noshow_minutes"))
	if t.Seeding == "" {
		t.Seeding = "elo"
	}
	if t.Name == "" || (t.Format != FormatDoubleElim && t.Format != FormatSwiss && t.Format != FormatRoundRobin) || !ValidBestOf(t.BestOf) {
		b.editReply(i, "Pick a name, a format and best of 1, 3 or 5.")
		return
	}
	if raw := optString(opts, "signup_deadline"); raw != "" {
		dl, err := time.ParseInLocation("2006-01-02 15:04", raw, b.zone())
		if err != nil || !dl.After(b.now()) {
			b.editReply(i, "Sign-up deadline must be a future time like `2026-12-20 18:00` (Eastern).")
			return
		}
		t.SignupDeadline = dl
	}
	if g.TournamentChannel == "" && g.BattleChannel == "" {
		b.editReply(i, "Set a tournament channel first with /setup.")
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.store.CreateTournament(ctx, t); err != nil {
		if errors.Is(err, ErrActiveTournament) {
			b.editReply(i, "This server already has a tournament in sign-ups or running. Finish or cancel it first.")
			return
		}
		log.Printf("create tournament: %v", err)
		b.editReply(i, "Couldn't create it. Try again.")
		return
	}
	log.Printf("tournament %d created in %s by %s", t.ID, g.GuildID, i.Member.User.ID)
	b.renderTournament(ctx, t)
	dl := ""
	if !t.SignupDeadline.IsZero() {
		dl = " Sign-ups close " + ts(t.SignupDeadline, "f") + "."
	}
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s created the tournament **%s**.", mention(i.Member.User.ID), escapeName(t.Name)))
	b.editReply(i, fmt.Sprintf("Created **%s**. Players join with `/tournament join`.%s Start it with `/tournament-admin start`.", escapeName(t.Name), dl))
}

func (b *Bot) tJoin(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || t.State != TStateSignup {
		b.editReply(i, "There's no tournament taking sign-ups here right now.")
		return
	}
	if !t.SignupDeadline.IsZero() && b.now().After(t.SignupDeadline) {
		b.editReply(i, "Sign-ups for **"+escapeName(t.Name)+"** are closed.")
		return
	}
	user := i.Member.User.ID
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if len(ps) == 0 {
		b.editReply(i, "Link your game profile first with /link, then join.")
		return
	}
	if b.bannedSet(ctx)[user] {
		b.editReply(i, "A banned game profile can't join tournaments.")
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
	b.renderTournament(ctx, t)
	b.editReply(i, "You're in **"+escapeName(t.Name)+"**. Good luck!")
}

func (b *Bot) tLeave(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil || (t.State != TStateSignup && t.State != TStateCheckIn) {
		b.editReply(i, "You can only leave before the tournament starts (use `/tournament drop` after that).")
		return
	}
	if ok, _ := b.store.RemovePlayer(ctx, t.ID, i.Member.User.ID); !ok {
		b.editReply(i, "You weren't signed up.")
		return
	}
	b.renderTournament(ctx, t)
	b.editReply(i, "You've left **"+escapeName(t.Name)+"**.")
}

// SeedPlayers orders players by rating (desc, ties by id) or randomly, and numbers the seeds from 1.
func SeedPlayers(ps []TPlayer, seeding string, rnd *mrand.Rand) []TPlayer {
	out := append([]TPlayer(nil), ps...)
	if seeding == "random" && rnd != nil {
		rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	} else {
		sort.Slice(out, func(i, j int) bool {
			if out[i].Rating != out[j].Rating {
				return out[i].Rating > out[j].Rating
			}
			return out[i].ID < out[j].ID
		})
	}
	for k := range out {
		out[k].Seed = k + 1
	}
	return out
}

func (b *Bot) tStart(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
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
	if t.State == TStateSignup && t.CheckInMinutes > 0 {
		b.openCheckIn(ctx, t, ps)
		b.editReply(i, fmt.Sprintf("Check-in is open until %s. Players press **Check in**; run `/tournament-admin start` again to start early.", ts(t.CheckInEnds, "t")))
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
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s started **%s** with %d players.", mention(i.Member.User.ID), escapeName(t.Name), len(ps)))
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
func (b *Bot) openCheckIn(ctx context.Context, t *Tournament, ps []TPlayer) {
	t.State, t.CheckInEnds = TStateCheckIn, b.now().Add(time.Duration(t.CheckInMinutes)*time.Minute)
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	msg, err := b.sendTo(b.tChannel(t), CheckInText(t, ps), CheckInButtons(t), firstN(ids, 100))
	if err == nil {
		t.CheckInChannel, t.CheckInMsg = msg.ChannelID, msg.ID
	}
	_ = b.store.SaveTournament(ctx, t)
	b.renderTournament(ctx, t)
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
	ps = SeedPlayers(ps, t.Seeding, mrand.New(mrand.NewSource(b.now().UnixNano())))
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
			_ = b.store.SaveTournament(ctx, t)
			_, _ = b.sendTo(b.tChannel(t), "**"+escapeName(t.Name)+"** was cancelled: fewer than 2 players checked in.", nil, nil)
			b.renderTournament(ctx, t)
			b.modLog(ctx, t.GuildID, "🏟️ **"+escapeName(t.Name)+"** was cancelled: fewer than 2 players checked in.")
			continue
		}
		if msg := b.startTournament(ctx, t, in); msg == "" {
			b.modLog(ctx, t.GuildID, fmt.Sprintf("🏟️ **%s** started after check-in with %d players.", escapeName(t.Name), len(in)))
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
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil || t.State != TStateCheckIn {
		b.followup(i, "Check-in is closed.")
		return
	}
	ps, err := b.store.Players(ctx, tid)
	if err != nil {
		return
	}
	found := false
	for k := range ps {
		if ps[k].ID == i.Member.User.ID {
			ps[k].CheckedIn, found = true, true
		}
	}
	if !found {
		b.followup(i, "You're not signed up for this tournament.")
		return
	}
	_ = b.store.SavePlayers(ctx, tid, ps)
	text := CheckInText(t, ps)
	comps := CheckInButtons(t)
	_, _ = b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.CheckInMsg, Channel: t.CheckInChannel, Content: &text,
		Components: &comps, AllowedMentions: noMentions()})
	b.followup(i, "You're checked in. Good luck!")
}

// tDrop: a player drops out: before the start it is /tournament leave; after it, they forfeit their remaining sets.
func (b *Bot) tDrop(i *discordgo.InteractionCreate, g *GuildConfig) {
	ctx, cancel := b.ctx()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	cancel()
	if err == nil && t != nil && t.State != TStateRunning {
		b.tLeave(i, g)
		return
	}
	b.defer_(i, true)
	ctx, cancel = b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, _, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	user := i.Member.User.ID
	ps, _ := b.store.Players(ctx, t.ID)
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
	_ = b.store.SavePlayers(ctx, t.ID, ps)
	b.advance(ctx, t)
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s dropped out of **%s** (remaining sets forfeited).", mention(user), escapeName(t.Name)))
	b.editReply(i, "You've dropped out of **"+escapeName(t.Name)+"**; your remaining sets are forfeited.")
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
	for _, m := range ms {
		if m.State == TMPlayable && m.PlayableAt.IsZero() {
			m.PlayableAt = now
			if t.RoundHours > 0 {
				m.Deadline = now.Add(time.Duration(t.RoundHours) * time.Hour)
			}
		}
	}
	if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
		log.Printf("save tournament %d: %v", t.ID, err)
		return
	}
	b.postPairings(ctx, t, ms)
	if champion != "" && champion != ByeID {
		b.finishTournament(ctx, t, champion)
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
	codes := b.codeMap(ctx)
	dirty := false
	for _, m := range ms {
		if m.A == ByeID || m.B == ByeID || m.NotNeeded {
			continue
		}
		text, comps := PairingText(t, m, codes), PairingButtons(t, m)
		hash := pairingHash(text, comps)
		switch {
		case m.MsgID == "" && m.State == TMPlayable:
			msg, err := b.sendTo(ch, text, comps, []string{m.A, m.B})
			if err != nil {
				log.Printf("pairing post %d/%d: %v", t.ID, m.Key, err)
				continue
			}
			m.MsgChannel, m.MsgID, m.MsgHash, dirty = msg.ChannelID, msg.ID, hash, true
		case m.MsgID != "" && m.MsgHash != hash:
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text,
				Components: &comps, AllowedMentions: noMentions()}); err != nil {
				log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
				continue
			}
			m.MsgHash, dirty = hash, true
		}
	}
	if dirty {
		_ = b.store.SaveTMatches(ctx, t.ID, ms)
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

// renderTournament posts or edits the bracket message.
func (b *Bot) renderTournament(ctx context.Context, t *Tournament) {
	text := b.tournamentText(ctx, t)
	if t.BracketMsg != "" {
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: t.BracketMsg, Channel: t.BracketChannel, Content: &text,
			AllowedMentions: noMentions()}); err == nil {
			return
		}
	}
	msg, err := b.sendTo(b.tChannel(t), text, nil, nil)
	if err != nil {
		log.Printf("bracket post %d: %v", t.ID, err)
		return
	}
	t.BracketChannel, t.BracketMsg = msg.ChannelID, msg.ID
	_ = b.store.SaveTournament(ctx, t)
}

func (b *Bot) tournamentText(ctx context.Context, t *Tournament) string {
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
	text := TournamentText(t, ms, st, names)
	if t.State == TStateSignup || t.State == TStateCheckIn {
		var who []string
		for _, p := range ps {
			who = append(who, escapeName(names[p.ID]))
		}
		text += fmt.Sprintf("\nSigned up (%d): %s", len(ps), strings.Join(who, ", "))
		text = truncRunes(text, 1950)
	}
	return text
}

func (b *Bot) tBracket(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	t, err := b.store.LatestTournament(ctx, g.GuildID)
	if err != nil || t == nil {
		b.editReply(i, "No tournaments here yet.")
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

func (b *Bot) tForfeit(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	u := optUser(b.s, opts, "player")
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, _, ok := b.activeRunning(ctx, i, g)
	if !ok || u == nil {
		return
	}
	ps, _ := b.store.Players(ctx, t.ID)
	// A mod who still plays in this tournament doesn't forfeit others (that decides their sets); /tournament drop
	// is for themselves (batch 16, owner).
	for _, p := range ps {
		if p.ID == i.Member.User.ID && !p.Dropped {
			b.editReply(i, "You play in this tournament, so another mod has to forfeit players. (Use `/tournament drop` to leave it yourself.)")
			return
		}
	}
	found := false
	for k := range ps {
		if ps[k].ID == u.ID {
			ps[k].Dropped, found = true, true
		}
	}
	if !found {
		b.editReply(i, mention(u.ID)+" isn't in this tournament.")
		return
	}
	_ = b.store.SavePlayers(ctx, t.ID, ps)
	log.Printf("tournament %d: mod %s forfeited %s", t.ID, i.Member.User.ID, u.ID)
	b.advance(ctx, t)
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s forfeited %s out of **%s**.", mention(i.Member.User.ID), mention(u.ID), escapeName(t.Name)))
	b.editReply(i, mention(u.ID)+" forfeits and is out of **"+escapeName(t.Name)+"**.")
}

func (b *Bot) tSetResult(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	n, aw, bw := int(optInt(opts, "match")), int(optInt(opts, "a_wins")), int(optInt(opts, "b_wins"))
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ms, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	if n < 1 || n > len(ms) {
		b.editReply(i, "There's no match #"+strconv.Itoa(n)+".")
		return
	}
	m := ms[n-1]
	if PlayedIn(i.Member.User.ID, m.A, m.B) {
		b.editReply(i, OwnMatchText)
		return
	}
	if m.State == TMWaiting || m.A == ByeID || m.B == ByeID || m.NotNeeded {
		b.editReply(i, "Match #"+strconv.Itoa(n)+" isn't playable (its players aren't known yet, or it's a bye).")
		return
	}
	if !ValidSetScore(t.BestOf, aw, bw) {
		b.editReply(i, fmt.Sprintf("That isn't a best of %d result: the winner needs exactly %d wins and the other player fewer.", t.BestOf, Need(t.BestOf)))
		return
	}
	if m.State == TMDone {
		hs := b.setsWithSessions(ctx, t.ID)
		ok, blockers := CanRollback(ms, m.Key, t.Format == FormatSwiss, func(k int) bool { return hs[k] })
		if !ok {
			b.editReply(i, "Later sets already depend on this one and were played: "+keyList(blockers)+". Correct those first (newest first).")
			return
		}
		b.markChanged(Rollback(ms, m.Key))
	}
	SetResult(m, aw, bw, "mod:"+i.Member.User.ID)
	_ = b.store.SaveTMatches(ctx, t.ID, ms)
	log.Printf("tournament %d: mod %s set match %d to %d-%d", t.ID, i.Member.User.ID, n, aw, bw)
	b.advance(ctx, t)
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s set **%s** match %d: %s %d–%d %s.", mention(i.Member.User.ID), escapeName(t.Name), n, mention(m.A), aw, bw, mention(m.B)))
	b.editReply(i, fmt.Sprintf("Match #%d set: %s %d–%d %s.", n, mention(m.A), aw, bw, mention(m.B)))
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
		text := "↩️ This pairing changed after a result correction; see the new pairing post."
		empty := []discordgo.MessageComponent{}
		_, _ = b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: r.ID, Channel: r.Channel, Content: &text, Components: &empty,
			AllowedMentions: noMentions()})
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
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ms, ok := b.activeRunning(ctx, i, g)
	if !ok {
		return
	}
	if t.Format != FormatSwiss && t.Format != FormatRoundRobin {
		b.editReply(i, "Only Swiss and round robin tournaments have rounds to start; the bracket moves on by itself.")
		return
	}
	var open []string
	for _, m := range ms {
		if m.Round == t.Round && m.State != TMDone {
			open = append(open, "#"+strconv.Itoa(m.Key+1))
		}
	}
	if len(open) > 0 {
		b.editReply(i, "Round "+strconv.Itoa(t.Round)+" still has open matches: "+strings.Join(open, ", ")+". Use set-result or forfeit for them first.")
		return
	}
	b.advance(ctx, t)
	b.editReply(i, "Done: next round posted (or the tournament finished).")
}

func (b *Bot) tCancel(i *discordgo.InteractionCreate, g *GuildConfig) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil {
		b.editReply(i, "There's no tournament to cancel.")
		return
	}
	t.State, t.FinishedAt = TStateCancelled, b.now()
	_ = b.store.SaveTournament(ctx, t)
	log.Printf("tournament %d cancelled by %s", t.ID, i.Member.User.ID)
	b.modLog(ctx, g.GuildID, fmt.Sprintf("🏟️ %s cancelled **%s**.", mention(i.Member.User.ID), escapeName(t.Name)))
	b.renderTournament(ctx, t)
	b.editReply(i, "**"+escapeName(t.Name)+"** cancelled.")
}

// finishTournament: state, champion role (it moves to the new champion), announcement.
func (b *Bot) finishTournament(ctx context.Context, t *Tournament, champion string) {
	t.State, t.Champion, t.FinishedAt = TStateFinished, champion, b.now()
	log.Printf("tournament %d finished: champion %s", t.ID, champion)
	b.giveChampionRole(ctx, t.GuildID, champion)
	_, _ = b.sendTo(b.tChannel(t), fmt.Sprintf("🏆 %s wins **%s**! Congratulations!", mention(champion), escapeName(t.Name)), nil, []string{champion})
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
		hoist, mentionable := true, false
		r, err := b.s.GuildRoleCreate(guildID, &discordgo.RoleParams{Name: ChampionRoleName, Hoist: &hoist, Mentionable: &mentionable})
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

// ApplySession adds a final session's battle wins to set m (sessA = the session's side A, sc in the session frame)
// and decides it when one player has the required wins and more wins than the other. decided=false leaves the set
// open (also on an exact tie at or past the required wins: the mods decide, see SetTie).
func ApplySession(bo int, m *TMatch, sessA string, sc Score) bool {
	aw, bw := sc.A, sc.B
	if m.A != sessA {
		aw, bw = sc.B, sc.A
	}
	m.AWins += aw
	m.BWins += bw
	if DecideSet(bo, m.AWins, m.BWins) == "" {
		return false
	}
	SetResult(m, m.AWins, m.BWins, "play")
	return true
}

// DeadlineAction: what to do with an open set at now: "a"/"b" = that player advances (the only one who pressed
// Ready), "flag" = tell the mods, "" = nothing yet (no deadline, not passed, a session still being reported (busy),
// already flagged).
func DeadlineAction(m *TMatch, now time.Time, busy bool) string {
	if m.State != TMPlayable || m.Deadline.IsZero() || now.Before(m.Deadline) || busy || m.Flagged {
		return ""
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
func (b *Bot) onTournamentSession(ctx context.Context, m *Match) {
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil || t.State != TStateRunning {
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
	for _, x := range sessions {
		if x.Report.State != StateFinal {
			continue
		}
		if sc, ok := ParseClaim(x.Report.Outcome); ok {
			ss = append(ss, SetSession{ID: x.ID, A: x.A, Score: sc})
		}
	}
	aw, bw, winner, tie, _ := RecomputeSet(t.BestOf, set.A, ss)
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
			ok, blockers := CanRollback(ms, set.Key, t.Format == FormatSwiss, func(k int) bool { return k != set.Key && hs[k] })
			if !ok {
				modNote = fmt.Sprintf("⚠️ **%s** match %d (%s vs %s): a session changed after the set was decided, so its result would now be %d–%d, but later sets (%s) were already played. Check it and use `/tournament-admin set-result` if needed.",
					escapeName(t.Name), set.Key+1, mention(set.A), mention(set.B), aw, bw, keyList(blockers))
				break
			}
			b.markChanged(Rollback(ms, set.Key))
			if winner != "" {
				SetResult(set, aw, bw, "play")
			} else {
				Reopen(set)
				set.AWins, set.BWins = aw, bw
				notes = append(notes, fmt.Sprintf("↩️ **%s** match %d: a match was cancelled by a mod, so the set is open again at %d–%d (first to %d).",
					escapeName(t.Name), set.Key+1, aw, bw, Need(t.BestOf)))
			}
			b.modLog(ctx, t.GuildID, fmt.Sprintf("🏟️ **%s** match %d was recomputed after a session change: %s %d–%d %s.",
				escapeName(t.Name), set.Key+1, mention(set.A), aw, bw, mention(set.B)))
		}
	} else {
		prevA, prevB := set.AWins, set.BWins
		set.AWins, set.BWins = aw, bw
		switch {
		case winner != "":
			SetResult(set, aw, bw, "play")
		case tie && !set.TieFlagged:
			set.TieFlagged = true
			modNote = fmt.Sprintf("⚖️ **%s** match %d: %s and %s are tied %d–%d at or past the %d wins needed. The set stays open (the next session counts) unless you decide it with `/tournament-admin set-result`.",
				escapeName(t.Name), set.Key+1, mention(set.A), mention(set.B), aw, bw, Need(t.BestOf))
		case (aw != prevA || bw != prevB) && aw+bw > 0:
			notes = append(notes, fmt.Sprintf("🏟️ Match %d: %s vs %s is %d–%d, first to %d. Play on: your next match counts toward the set (or a mod sets the result).",
				set.Key+1, mention(set.A), mention(set.B), aw, bw, Need(t.BestOf)))
		}
	}
	if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
		return
	}
	for _, n := range notes {
		_, _ = b.sendTo(b.tChannel(t), n, nil, []string{set.A, set.B})
	}
	if modNote != "" {
		b.modQueueNote(ctx, t.GuildID, modNote)
	}
	b.advance(ctx, t)
}

// modQueueNote posts to a server's mod queue (and the mod log).
func (b *Bot) modQueueNote(ctx context.Context, guildID, text string) {
	if g := b.guild(guildID); g != nil && g.ModQueueChannel != "" {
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

// tournamentTick: deadline reminders (no-ping edits of the pairing post) and deadlines of open sets.
func (b *Bot) tournamentTick(ctx context.Context) {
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
				b.modLog(ctx, t.GuildID, fmt.Sprintf("⏰ **%s** match %d: %s advances (deadline; only they pressed Ready).", escapeName(t.Name), m.Key+1, mention(w)))
			case "flag":
				m.Flagged, changed = true, true
				b.modQueueNote(ctx, t.GuildID, fmt.Sprintf("⏰ **%s** match %d (%s): %s vs %s passed its deadline. Use `/tournament-admin set-result` or `/tournament-admin forfeit`.",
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
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil {
		b.followup(i, "Couldn't load the tournament. Try again.")
		return
	}
	ms, err := b.store.TMatches(ctx, tid)
	if err != nil || key < 0 || key >= len(ms) {
		b.followup(i, "Couldn't load the match. Try again.")
		return
	}
	m, user := ms[key], i.Member.User.ID
	switch {
	case m.State != TMPlayable:
		b.followup(i, "This match is already decided.")
		return
	case user == m.A:
		m.ReadyA = true
	case user == m.B:
		m.ReadyB = true
	default:
		b.followup(i, "This isn't your match.")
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
