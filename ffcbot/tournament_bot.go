package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Discord side of tournaments (tournament.go has the rules). All changes run under b.mu, like match reports.

const ChampionRoleName = "FFC Champion"

var tournamentCommand = &discordgo.ApplicationCommand{
	Name: "tournament", Description: "Tournaments",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "create", Description: "Mods: create a tournament (sign-ups open)",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionString, Name: "name", Description: "Tournament name", Required: true, MaxLength: 60},
				{Type: discordgo.ApplicationCommandOptionString, Name: "format", Description: "Format", Required: true, Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Double elimination", Value: FormatDoubleElim}, {Name: "Swiss", Value: FormatSwiss}}},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "best_of", Description: "Battles per set", Required: true, Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Best of 1", Value: 1}, {Name: "Best of 3", Value: 3}, {Name: "Best of 5", Value: 5}}},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "rated", Description: "Count for Elo (outside the daily limits)", Required: true},
				{Type: discordgo.ApplicationCommandOptionString, Name: "signup_deadline", Description: "Sign-ups close at YYYY-MM-DD HH:MM (Eastern)"},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "round_hours", Description: "Hours to play each set (0 = no deadline)", MinValue: ptrF(0), MaxValue: 720},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "swiss_rounds", Description: "Swiss rounds (default: enough for a clear winner)", MinValue: ptrF(1), MaxValue: 15},
				{Type: discordgo.ApplicationCommandOptionString, Name: "seeding", Description: "Seeding", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "By Elo", Value: "elo"}, {Name: "Random", Value: "random"}}},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "bracket_reset", Description: "Double elimination: replay the grand final if the losers-bracket player wins it"},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "join", Description: "Join this server's open tournament"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "leave", Description: "Leave before it starts"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "start", Description: "Mods: close sign-ups, seed and post the bracket"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "bracket", Description: "Show the bracket / standings"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "forfeit", Description: "Mods: a player forfeits (drops out)",
			Options: []*discordgo.ApplicationCommandOption{{Type: discordgo.ApplicationCommandOptionUser, Name: "player", Description: "The player", Required: true}}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "set-result", Description: "Mods: set a match's result",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "match", Description: "Match number (#n on the bracket)", Required: true, MinValue: ptrF(1)},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "a_wins", Description: "Battle wins of the first-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
				{Type: discordgo.ApplicationCommandOptionInteger, Name: "b_wins", Description: "Battle wins of the second-listed player", Required: true, MinValue: ptrF(0), MaxValue: 5},
			}},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "next-round", Description: "Mods (Swiss): start the next round"},
		{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "cancel", Description: "Mods: cancel the tournament"},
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

func (b *Bot) cmdTournament(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	sub, opts := subOpts(d)
	mod := map[string]bool{"create": true, "start": true, "forfeit": true, "set-result": true, "next-round": true, "cancel": true}
	if mod[sub] && !CanRunTournament(g, i.Member) {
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
	if r := b.cfg.SeasonRule(); r.Loc != nil {
		return r.Loc
	}
	return time.UTC
}

func (b *Bot) tCreate(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	b.defer_(i, true)
	t := &Tournament{GuildID: g.GuildID, Name: optString(opts, "name"), Format: optString(opts, "format"), BestOf: int(optInt(opts, "best_of")),
		Seeding: optString(opts, "seeding"), RoundHours: int(optInt(opts, "round_hours")), SwissRounds: int(optInt(opts, "swiss_rounds")),
		CreatedBy: i.Member.User.ID}
	t.Rated, _ = optBool(opts, "rated")
	t.BracketReset, _ = optBool(opts, "bracket_reset")
	if t.Seeding == "" {
		t.Seeding = "elo"
	}
	if t.Name == "" || (t.Format != FormatDoubleElim && t.Format != FormatSwiss) || !ValidBestOf(t.BestOf) {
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
	b.editReply(i, fmt.Sprintf("Created **%s**. Players join with `/tournament join`.%s Start it with `/tournament start`.", escapeName(t.Name), dl))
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
	if err != nil || t == nil || t.State != TStateSignup {
		b.editReply(i, "You can only leave before the tournament starts (ask a mod to forfeit you after that).")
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
func SeedPlayers(ps []TPlayer, seeding string, rnd *rand.Rand) []TPlayer {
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
	if err != nil || t == nil || t.State != TStateSignup {
		b.editReply(i, "There's no tournament in sign-ups here.")
		return
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil || len(ps) < 2 {
		b.editReply(i, "A tournament needs at least 2 players.")
		return
	}
	// Ratings at the start (fresh, for seeding and Swiss tiebreaks).
	if rs, err := b.store.Ratings(ctx); err == nil {
		for k := range ps {
			if r := rs[ps[k].ID]; r != nil {
				ps[k].Rating = r.Rating
			}
		}
	}
	ps = SeedPlayers(ps, t.Seeding, rand.New(rand.NewSource(b.now().UnixNano())))
	if err := b.store.SavePlayers(ctx, t.ID, ps); err != nil {
		b.editReply(i, "Couldn't save the seeds. Try again.")
		return
	}
	var ms []*TMatch
	if t.Format == FormatDoubleElim {
		ms = NewDoubleElim(len(ps), t.BracketReset)
	} else {
		if t.SwissRounds == 0 {
			t.SwissRounds = SwissRounds(len(ps))
		}
	}
	t.State, t.StartedAt, t.Round = TStateRunning, b.now(), 1
	if t.Format == FormatSwiss {
		ms = SwissRoundMatches(nil, ps, 1)
	}
	if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
		b.editReply(i, "Couldn't save the bracket. Try again.")
		return
	}
	if err := b.store.SaveTournament(ctx, t); err != nil {
		b.editReply(i, "Couldn't start it. Try again.")
		return
	}
	log.Printf("tournament %d started with %d players", t.ID, len(ps))
	b.advance(ctx, t)
	b.editReply(i, fmt.Sprintf("**%s** has started with %d players.", escapeName(t.Name), len(ps)))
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
	if t.Format == FormatDoubleElim {
		ResolveDoubleElim(ms, seeds, dropped)
		champion = DoubleElimChampion(ms)
	} else {
		// Dropped players lose their open Swiss sets.
		for _, m := range ms {
			if m.State == TMPlayable && (dropped[m.A] || dropped[m.B]) {
				w, l := m.A, m.B
				if dropped[m.A] && !dropped[m.B] {
					w, l = m.B, m.A
				}
				m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, "forfeit"
			}
		}
		if roundDone(ms, t.Round) {
			if t.Round >= t.SwissRounds || activeCount(ps) < 2 {
				ids := make([]string, 0, len(ps))
				rating := map[string]float64{}
				for _, p := range ps {
					ids = append(ids, p.ID)
					rating[p.ID] = p.Rating
				}
				if st := SwissStandings(ids, rating, ms); len(st) > 0 {
					champion = st[0].ID
				}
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
		if m.Bracket == BracketSwiss && m.Round == round {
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

// postPairings posts a pairing message for each playable set without one, and edits the ones that changed.
func (b *Bot) postPairings(ctx context.Context, t *Tournament, ms []*TMatch) {
	ch := b.tChannel(t)
	dirty := false
	for _, m := range ms {
		if m.A == ByeID || m.B == ByeID || m.NotNeeded {
			continue
		}
		text, comps := PairingText(t, m), PairingButtons(t, m)
		switch {
		case m.MsgID == "" && m.State == TMPlayable:
			msg, err := b.sendTo(ch, text, comps, []string{m.A, m.B})
			if err != nil {
				log.Printf("pairing post %d/%d: %v", t.ID, m.Key, err)
				continue
			}
			m.MsgChannel, m.MsgID, dirty = msg.ChannelID, msg.ID, true
		case m.MsgID != "":
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: m.MsgID, Channel: m.MsgChannel, Content: &text,
				Components: &comps, AllowedMentions: noMentions()}); err != nil {
				log.Printf("pairing edit %d/%d: %v", t.ID, m.Key, err)
			}
		}
	}
	if dirty {
		_ = b.store.SaveTMatches(ctx, t.ID, ms)
	}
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
	if t.Format == FormatSwiss {
		st = SwissStandings(ids, rating, ms)
	}
	text := TournamentText(t, ms, st, names)
	if t.State == TStateSignup {
		var who []string
		for _, p := range ps {
			who = append(who, escapeName(names[p.ID]))
		}
		text += fmt.Sprintf("\nSigned up (%d): %s", len(ps), strings.Join(who, ", "))
		if len(text) > 1950 {
			text = text[:1950] + "…"
		}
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
	b.editReply(i, b.tournamentText(ctx, t))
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
	if n < 1 || n > len(ms) || ms[n-1].State != TMPlayable {
		b.editReply(i, "Match #"+strconv.Itoa(n)+" isn't waiting for a result.")
		return
	}
	m := ms[n-1]
	w := DecideSet(t.BestOf, aw, bw)
	if w == "" {
		b.editReply(i, fmt.Sprintf("In best of %d one player needs exactly %d wins.", t.BestOf, Need(t.BestOf)))
		return
	}
	SetResult(m, aw, bw, "mod:"+i.Member.User.ID)
	_ = b.store.SaveTMatches(ctx, t.ID, ms)
	log.Printf("tournament %d: mod %s set match %d to %d-%d", t.ID, i.Member.User.ID, n, aw, bw)
	b.advance(ctx, t)
	b.editReply(i, fmt.Sprintf("Match #%d set: %s %d–%d %s.", n, mention(m.A), aw, bw, mention(m.B)))
}

// SetResult decides set m with aw/bw battle wins (first-listed / second-listed player).
func SetResult(m *TMatch, aw, bw int, by string) {
	m.AWins, m.BWins, m.State, m.DecidedBy = aw, bw, TMDone, by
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
	if t.Format != FormatSwiss {
		b.editReply(i, "Only Swiss tournaments have rounds to start; the bracket moves on by itself.")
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

// FindSetForPair: the open set between a and b (either order) that a session starting at `at` decides: playable,
// no session attached, opened before the session started.
func FindSetForPair(ms []*TMatch, a, b string, at time.Time) *TMatch {
	for _, m := range ms {
		if m.State != TMPlayable || m.SessionID != 0 || m.A == ByeID || m.B == ByeID {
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
// and decides it when someone reached the required wins. decided=false leaves the set open for the next session.
func ApplySession(bo int, m *TMatch, sessA string, sc Score) bool {
	aw, bw := sc.A, sc.B
	if m.A != sessA {
		aw, bw = sc.B, sc.A
	}
	m.AWins += aw
	m.BWins += bw
	m.SessionID = 0
	if DecideSet(bo, m.AWins, m.BWins) == "" {
		return false
	}
	SetResult(m, m.AWins, m.BWins, "play")
	return true
}

// DeadlineAction: what to do with an open set at now: "a"/"b" = that player advances (the only one who pressed
// Ready), "flag" = tell the mods, "" = nothing yet (no deadline, not passed, a session in progress, already flagged).
func DeadlineAction(m *TMatch, now time.Time) string {
	if m.State != TMPlayable || m.Deadline.IsZero() || now.Before(m.Deadline) || m.SessionID != 0 || m.Flagged {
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

// onTournamentSession: a session attached to a set reached a final state (final, void, expired).
func (b *Bot) onTournamentSession(ctx context.Context, m *Match) {
	t, err := b.store.Tournament(ctx, m.TID)
	if err != nil || t.State != TStateRunning {
		return
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil || m.TKey >= len(ms) {
		return
	}
	set := ms[m.TKey]
	if set.SessionID != m.ID || set.State != TMPlayable {
		return
	}
	note := ""
	if sc, ok := ParseClaim(m.Report.Outcome); ok && m.Report.State == StateFinal {
		if !ApplySession(t.BestOf, set, m.A, sc) {
			note = fmt.Sprintf("🏟️ Match %d: %s vs %s is %d–%d, first to %d. Play on: your next session counts toward the set (or a mod sets the result).",
				set.Key+1, mention(set.A), mention(set.B), set.AWins, set.BWins, Need(t.BestOf))
		}
	} else {
		set.SessionID = 0 // didn't finish, voided or expired: the set stays open
	}
	if err := b.store.SaveTMatches(ctx, t.ID, ms); err != nil {
		return
	}
	if note != "" {
		_, _ = b.sendTo(b.tChannel(t), note, nil, []string{set.A, set.B})
	}
	b.advance(ctx, t)
}

// tournamentTick: deadlines of open sets.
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
		changed := false
		for _, m := range ms {
			switch act := DeadlineAction(m, now); act {
			case ClaimA, ClaimB:
				w, l := m.A, m.B
				if act == ClaimB {
					w, l = m.B, m.A
				}
				m.State, m.Winner, m.Loser, m.Forfeit, m.DecidedBy = TMDone, w, l, true, "deadline"
				changed = true
			case "flag":
				m.Flagged, changed = true, true
				if g := b.guild(t.GuildID); g != nil && g.ModQueueChannel != "" {
					_, _ = b.sendTo(g.ModQueueChannel, fmt.Sprintf("⏰ **%s** match %d (%s): %s vs %s passed its deadline. Use `/tournament set-result` or `/tournament forfeit`.",
						escapeName(t.Name), m.Key+1, RoundLabel(m), mention(m.A), mention(m.B)), nil, nil)
				}
			}
		}
		if changed {
			if err := b.store.SaveTMatches(ctx, t.ID, ms); err == nil {
				b.advance(ctx, t)
			}
		}
	}
}

// onReadyButton: a player says they're ready to play their set.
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
	ctx, cancel := b.ctx()
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	t, err := b.store.Tournament(ctx, tid)
	if err != nil {
		return
	}
	ms, err := b.store.TMatches(ctx, tid)
	if err != nil || key < 0 || key >= len(ms) {
		return
	}
	m, user := ms[key], i.Member.User.ID
	switch {
	case m.State != TMPlayable:
		b.replyEphemeral(i, "This match is already decided.")
		return
	case user == m.A:
		m.ReadyA = true
	case user == m.B:
		m.ReadyB = true
	default:
		b.replyEphemeral(i, "This isn't your match.")
		return
	}
	b.ackUpdate(i)
	_ = b.store.SaveTMatches(ctx, tid, ms)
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
