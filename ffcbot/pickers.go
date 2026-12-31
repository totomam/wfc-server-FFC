package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Pickers instead of typed ids (batch 17c, owner-approved). Autocomplete for:
//   - /match set-score|void match: recent matches as "#123 · Alice vs Bob · Fri Dec 11, 8:15 PM ET · final 3–2"
//     (void: only the ones that can still be voided);
//   - /restore ref: the pending R-codes with their candidate count; /restore resolve|check profile: that review's
//     candidates;
//   - /tournament-admin set-result set: the running tournament's sets with their players (open ones first);
//     /tournament-admin forfeit player: its players still in; /tournament bracket and /tournament-admin export
//     tournament: this server's tournaments by name;
//   - /unlink friend_code: your own linked profiles;
//   - tournament dates: presets (when.go).
// Free typing still works everywhere (Discord sends what was typed when no suggestion is picked). Autocomplete
// can't be deferred (3 s), so the game server gets 2 s and names come from caches only (quickName). Mod pickers
// answer only mods (anyone else gets no suggestions); they show nothing a mod couldn't already list.

const pickerTimeout = 2 * time.Second

// pickerCache: the pending restore reviews for the R-code pickers (one request per 30 s, not per keystroke).
var pickerCache struct {
	mu        sync.Mutex
	reviews   []RestoreReview
	reviewsAt time.Time
}

var errNoSuchTournament = errors.New("no such tournament")

// pickerMatchDays: how far back the /match pickers look (void works up to 7 days after a result).
const pickerMatchDays = 14

// focusedOption: the option being typed (inside a subcommand, if any), the subcommand name and its siblings.
func focusedOption(d discordgo.ApplicationCommandInteractionData) (*discordgo.ApplicationCommandInteractionDataOption, string, []*discordgo.ApplicationCommandInteractionDataOption) {
	sub, opts := "", d.Options
	if len(opts) == 1 && (opts[0].Type == discordgo.ApplicationCommandOptionSubCommand || opts[0].Type == discordgo.ApplicationCommandOptionSubCommandGroup) {
		sub, opts = opts[0].Name, opts[0].Options
	}
	for _, o := range opts {
		if o.Focused {
			return o, sub, opts
		}
	}
	return nil, sub, opts
}

// optRaw: an option's value as typed (autocomplete sends partial text even for integer options).
func optRaw(o *discordgo.ApplicationCommandInteractionDataOption) string {
	if o == nil || o.Value == nil {
		return ""
	}
	switch v := o.Value.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatInt(int64(v), 10)
	}
	return strings.TrimSpace(fmt.Sprint(o.Value))
}

// optNamedRaw: a sibling option's raw value by name.
func optNamedRaw(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	for _, o := range opts {
		if o.Name == name {
			return optRaw(o)
		}
	}
	return ""
}

// choice builds an autocomplete choice with Discord's limits (name 1-100 characters).
func choice(name string, value any) *discordgo.ApplicationCommandOptionChoice {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\n", " "))
	if name == "" {
		name = fmt.Sprint(value)
	}
	return &discordgo.ApplicationCommandOptionChoice{Name: truncRunes(name, 100), Value: value}
}

// respondChoices answers an autocomplete request (at most 25 choices).
func (b *Bot) respondChoices(i *discordgo.InteractionCreate, choices []*discordgo.ApplicationCommandOptionChoice) {
	if len(choices) > 25 {
		choices = choices[:25]
	}
	if choices == nil {
		choices = []*discordgo.ApplicationCommandOptionChoice{}
	}
	// Batch 52 (bot audit B16): discordgo drops an empty choices list (omitempty), but Discord requires the field;
	// the answer is marshalled here so "no matches" is sent as "choices": [].
	body := autocompleteResult{Type: discordgo.InteractionApplicationCommandAutocompleteResult}
	body.Data.Choices = choices
	endpoint := discordgo.EndpointInteractionResponse(i.ID, i.Token)
	if _, err := b.s.RequestWithBucketID("POST", endpoint, body, endpoint); err != nil {
		log.Printf("autocomplete answer: %v", err)
	}
}

// autocompleteResult is an autocomplete answer whose choices field is always sent (batch 52, bot audit B16).
type autocompleteResult struct {
	Type discordgo.InteractionResponseType `json:"type"`
	Data struct {
		Choices []*discordgo.ApplicationCommandOptionChoice `json:"choices"`
	} `json:"data"`
}

// autocompletePickers answers every autocomplete request except /code's (bot.go).
func (b *Bot) autocompletePickers(i *discordgo.InteractionCreate, g *GuildConfig, d discordgo.ApplicationCommandInteractionData) {
	f, sub, opts := focusedOption(d)
	if f == nil {
		b.respondChoices(i, nil)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickerTimeout)
	defer cancel()
	typed := optRaw(f)
	var out []*discordgo.ApplicationCommandOptionChoice
	switch d.Name + " " + sub + " " + f.Name {
	case "match fix-score match", "match cancel match", "match set-score match", "match void match": // batch 43: renamed
		if CanModerate(g, i.Member) {
			out = b.matchChoices(ctx, g, typed, sub == "cancel" || sub == "void")
		}
	case "restore undo request": // only what was given back can be undone, and that isn't among the waiting requests
		if CanModerate(g, i.Member) {
			out = b.restoredRefChoices(ctx, g, typed)
		}
	case "restore resolve request", "restore dismiss request", "restore check request":
		if CanModerate(g, i.Member) {
			out = b.restoreRefChoices(ctx, typed)
		}
	case "restore resolve save", "restore check save":
		if CanModerate(g, i.Member) {
			out = b.restoreProfileChoices(ctx, optNamedRaw(opts, "request"), typed)
		}
	case "tournament-admin set-result set", "tournament-admin set-result match":
		if CanRunTournament(g, i.Member) {
			out = b.setChoices(ctx, g, optNamedRaw(opts, "tournament"), typed)
		}
	case "tournament-admin forfeit player":
		if CanRunTournament(g, i.Member) {
			out = b.tPlayerChoices(ctx, g, typed)
		}
	case "settings  home_server": // batch 21: equal21.go (no subcommand)
		out = b.homeChoices(i.Member.User.ID, typed)
	case "tournament bracket tournament":
		out = b.tournamentChoices(ctx, g, typed)
	case "tournament-admin export tournament", "tournament-admin manage tournament", "tournament-admin set-result tournament":
		if CanRunTournament(g, i.Member) {
			out = b.tournamentChoices(ctx, g, typed)
		}
	case "tournament-admin create signup_deadline", "tournament-admin create starts_at":
		if CanRunTournament(g, i.Member) {
			for _, c := range WhenChoices(typed, b.now(), b.zone()) {
				out = append(out, choice(c[0], c[1]))
			}
		}
	case "vivo  name": // batch 25: vivo.go (the roster, either name)
		out = b.vivoNameChoices(ctx, typed)
	case "mod tier-remove vivosaur": // batch 22: tierlist.go (the names on the list)
		out = b.vivoChoices(ctx, typed, false)
	case "mod tier-set vivosaur": // + the vivosaur_names config list
		if CanModerate(g, i.Member) {
			out = b.vivoChoices(ctx, typed, true)
		}
	case "mod tier-set tier":
		out = b.tierLabelChoices(typed)
	case "unlink  friend_code", "settings  unlink": // batch 29: /settings unlink
		out = b.unlinkChoices(ctx, i.Member.User.ID, typed)
	case "mod unlink-player friend_code": // batch 55 (U26): that player's games, then "All their games"
		if who := optNamedRaw(opts, "user"); CanModerate(g, i.Member) && who != "" {
			out = UnlinkPlayerChoices(b.unlinkChoices(ctx, who, typed), typed)
		}
	case "match enter time": // batch 55 (U26): past times to pick
		if CanModerate(g, i.Member) {
			for _, c := range PastWhenChoices(typed, b.now(), b.zone()) {
				out = append(out, choice(c[0], c[1]))
			}
		}
	}
	b.respondChoices(i, out)
}

// quickName: a member's name without asking Discord (autocomplete has no time for it): the display-name cache,
// the gateway state, the cached in-game name, else "player …1234".
func (b *Bot) quickName(guildID, id string) string {
	if IsTombstone(id) {
		return "(deleted player)"
	}
	b.namesMu.Lock()
	e, ok := b.names[guildID+":"+id]
	b.namesMu.Unlock()
	if ok && e.name != "" {
		return e.name
	}
	if b.s != nil && b.s.State != nil {
		if m, err := b.s.State.Member(guildID, id); err == nil && m.User != nil {
			switch {
			case m.Nick != "":
				return m.Nick
			case m.User.GlobalName != "":
				return m.User.GlobalName
			case m.User.Username != "":
				return m.User.Username
			}
		}
	}
	b.cacheMu.Lock()
	ign := b.ignOf[id]
	b.cacheMu.Unlock()
	if ign != "" {
		return ign
	}
	if len(id) > 4 {
		return "player …" + id[len(id)-4:]
	}
	return "player " + id
}

// matchStateText: a short state for the /match picker.
func matchStateText(m *Match) string {
	switch m.Report.State {
	case StatePending:
		return "no score yet"
	case StateWaiting:
		if m.Report.Mismatch() {
			return "scores differ"
		}
		return "one score in"
	case StateDisputed:
		if m.Report.DisputedBy != "" {
			return "a player says the score is wrong"
		}
		return "scores differ"
	case StateExpired:
		return "dropped"
	case StateVoid:
		return "cancelled"
	case StateFinal:
		if sc, ok := ParseClaim(m.Report.Outcome); ok {
			s := fmt.Sprintf("final %d–%d", sc.A, sc.B)
			if sc.D > 0 {
				s += fmt.Sprintf(" (%d D)", sc.D)
			}
			return s
		}
		if m.Report.takenOut() {
			return "final, doesn't count"
		}
		return "final, didn't finish"
	}
	return m.Report.State
}

// MatchChoiceName: "#123 · Alice vs Bob · Fri Dec 11, 8:15 PM ET · final 3–2".
func MatchChoiceName(m *Match, nameA, nameB string, loc *time.Location) string {
	return fmt.Sprintf("#%d · %s vs %s · %s · %s", m.ID, nameA, nameB, whenShort(m.StartedAt, loc), matchStateText(m))
}

// canVoidNow: what /match void accepts (Report.Void without changing anything).
func canVoidNow(m *Match, now time.Time) bool {
	cp := m.Report
	return cp.Void("x", now)
}

// canSetNow: what /mod match fix-score accepts (Report.SetScore without changing anything).
func canSetNow(m *Match, now time.Time) bool {
	cp := m.Report
	return m.Report.State != StateVoid && cp.SetScore(ClaimDNF, "x", now)
}

func (b *Bot) matchChoices(ctx context.Context, g *GuildConfig, typed string, voidOnly bool) []*discordgo.ApplicationCommandOptionChoice {
	return b.playerMatchChoices(ctx, g, typed, "", voidOnly)
}

// playerMatchChoices is matchChoices with only player's matches (player != "").
func (b *Bot) playerMatchChoices(ctx context.Context, g *GuildConfig, typed, player string, voidOnly bool) []*discordgo.ApplicationCommandOptionChoice {
	since := b.now().Add(-pickerMatchDays * 24 * time.Hour)
	var ms []*Match
	var err error
	if player == "" {
		ms, err = b.store.RecentMatches(ctx, since, 200)
	} else if ms, err = b.store.MatchesOf(ctx, player); err == nil {
		ms = slices.DeleteFunc(ms, func(m *Match) bool { return m.Report.State == StateSkipped || m.StartedAt.Before(since) })
		slices.SortStableFunc(ms, func(x, y *Match) int { return y.StartedAt.Compare(x.StartedAt) })
	}
	if err != nil {
		return nil
	}
	low := strings.ToLower(strings.TrimPrefix(typed, "#"))
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, m := range ms {
		if voidOnly && !canVoidNow(m, b.now()) {
			continue
		}
		if !voidOnly && !canSetNow(m, b.now()) {
			continue
		}
		name := MatchChoiceName(m, b.quickName(g.GuildID, m.A), b.quickName(g.GuildID, m.B), b.zone())
		if low != "" && !strings.HasPrefix(strconv.FormatInt(m.ID, 10), low) && !strings.Contains(strings.ToLower(name), low) {
			continue
		}
		out = append(out, choice(name, m.ID))
		if len(out) == 25 {
			break
		}
	}
	return out
}

// restoreReviewsCached: the pending reviews, at most 30 s old (every keystroke asks; the game server is asked again
// after that).
func (b *Bot) restoreReviewsCached(ctx context.Context) ([]RestoreReview, error) {
	pickerCache.mu.Lock()
	if pickerCache.reviews != nil && time.Since(pickerCache.reviewsAt) < 30*time.Second {
		rs := pickerCache.reviews
		pickerCache.mu.Unlock()
		return rs, nil
	}
	pickerCache.mu.Unlock()
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		// batch 31: a slow or failing game server: the last list (up to acKeep old) rather than none
		pickerCache.mu.Lock()
		defer pickerCache.mu.Unlock()
		if pickerCache.reviews != nil && time.Since(pickerCache.reviewsAt) < acKeep {
			return pickerCache.reviews, nil
		}
		return nil, err
	}
	pickerCache.mu.Lock()
	pickerCache.reviews, pickerCache.reviewsAt = rs, time.Now()
	pickerCache.mu.Unlock()
	return rs, nil
}

// RestoreRefChoiceName: "R-12 · Nate · 3 new saves · asked Fri Dec 11, 8:15 PM ET" (no friend code).
func RestoreRefChoiceName(r RestoreReview, loc *time.Location) string {
	return fmt.Sprintf("%s · %s · %s · asked %s", r.Ref, strings.TrimSpace(r.InGameName), plural(len(r.Candidates), "new save", "new saves"),
		whenShort(r.CreatedAt, loc))
}

func (b *Bot) restoreRefChoices(ctx context.Context, typed string) []*discordgo.ApplicationCommandOptionChoice {
	rs, err := b.restoreReviewsCached(ctx)
	if err != nil {
		return nil
	}
	low := strings.ToLower(typed)
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, r := range rs {
		name := RestoreRefChoiceName(r, b.zone())
		if low != "" && !strings.Contains(strings.ToLower(name), low) {
			continue
		}
		out = append(out, choice(name, r.Ref))
	}
	return out
}

// restoredRefChoices: the friend codes given back that can still be undone, newest first: "R-12 · given back Fri Dec 11, 8:15 PM ET by Nate".
func (b *Bot) restoredRefChoices(ctx context.Context, g *GuildConfig, typed string) []*discordgo.ApplicationCommandOptionChoice {
	if b.store == nil {
		return nil
	}
	ds, err := b.store.RestoresToUndo(ctx, 25)
	if err != nil {
		log.Printf("restores to undo: %v", err)
		return nil
	}
	low := strings.ToLower(typed)
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, d := range ds {
		name := fmt.Sprintf("%s · given back %s by %s", refText(d.Ref), whenShort(d.At, b.zone()), b.quickName(g.GuildID, d.ModID))
		if low == "" || strings.Contains(strings.ToLower(name), low) {
			out = append(out, choice(name, refText(d.Ref)))
		}
	}
	return out
}

// RestoreProfileChoiceName: "save 123 · Nate · created Dec 1 · 2 battle sessions" (+ "has played: can't be picked").
func RestoreProfileChoiceName(c RestoreCandidate, loc *time.Location) string {
	parts := []string{fmt.Sprintf("save %d", c.ThrowawayProfileID)}
	if c.ProfileCreatedAt == nil {
		parts = append(parts, "gone")
	} else {
		if c.InGameName != nil && strings.TrimSpace(*c.InGameName) != "" {
			parts = append(parts, strings.TrimSpace(*c.InGameName))
		}
		parts = append(parts, "created "+c.ProfileCreatedAt.In(loc).Format("Jan 2"))
	}
	if c.BattleSessions > 0 {
		parts = append(parts, plural(int(c.BattleSessions), "battle", "battles"))
	}
	if c.HasPlayed {
		parts = append(parts, "has played: can't be picked")
	}
	return strings.Join(parts, " · ")
}

func (b *Bot) restoreProfileChoices(ctx context.Context, refRaw, typed string) []*discordgo.ApplicationCommandOptionChoice {
	ref, ok := ParseRestoreRef(refRaw)
	if !ok {
		return nil
	}
	rs, err := b.restoreReviewsCached(ctx)
	if err != nil {
		return nil
	}
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, r := range rs {
		if r.ID != ref {
			continue
		}
		for _, c := range r.Candidates {
			if typed != "" && !strings.HasPrefix(strconv.FormatUint(uint64(c.ThrowawayProfileID), 10), typed) {
				continue
			}
			out = append(out, choice(RestoreProfileChoiceName(c, b.zone()), int64(c.ThrowawayProfileID)))
		}
	}
	return out
}

// SetChoiceName: "Set 3 · Winners R1 · Alice vs Bob · open" / "… · done 2–1 (a correction)".
func SetChoiceName(m *TMatch, nameA, nameB string) string {
	state := "open"
	if m.State == TMDone {
		state = fmt.Sprintf("done %d–%d (a correction)", m.AWins, m.BWins)
		if m.Forfeit {
			state = "not played (a correction)"
		}
	}
	return fmt.Sprintf("Set %d · %s · %s vs %s · %s", m.Key+1, RoundLabel(m), nameA, nameB, state)
}

// pickableSets: the sets set-result can take, open ones first (then decided ones, newest first).
func pickableSets(ms []*TMatch) []*TMatch {
	var open, done []*TMatch
	for _, m := range ms {
		if m.State == TMWaiting || m.A == ByeID || m.B == ByeID || m.NotNeeded || m.A == "" || m.B == "" {
			continue
		}
		if m.State == TMDone {
			if m.DecidedBy == "bye" {
				continue
			}
			done = append([]*TMatch{m}, done...)
		} else {
			open = append(open, m)
		}
	}
	return append(open, done...)
}

func (b *Bot) setChoices(ctx context.Context, g *GuildConfig, tournament, typed string) []*discordgo.ApplicationCommandOptionChoice {
	t, err := b.pickedTournament(ctx, g, tournament)
	if err == nil && t == nil {
		t = b.correctable(ctx, g.GuildID)
	}
	if err != nil || t == nil {
		return nil
	}
	ms, err := b.store.TMatches(ctx, t.ID)
	if err != nil {
		return nil
	}
	low := strings.ToLower(strings.TrimPrefix(typed, "#"))
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, m := range pickableSets(ms) {
		name := SetChoiceName(m, b.quickName(g.GuildID, m.A), b.quickName(g.GuildID, m.B))
		if low != "" && !strings.HasPrefix(strconv.Itoa(m.Key+1), low) && !strings.Contains(strings.ToLower(name), low) {
			continue
		}
		out = append(out, choice(name, int64(m.Key+1)))
	}
	return out
}

func (b *Bot) tPlayerChoices(ctx context.Context, g *GuildConfig, typed string) []*discordgo.ApplicationCommandOptionChoice {
	t, err := b.store.ActiveTournament(ctx, g.GuildID)
	if err != nil || t == nil {
		return nil
	}
	ps, err := b.store.Players(ctx, t.ID)
	if err != nil {
		return nil
	}
	low := strings.ToLower(typed)
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, p := range ps {
		if p.Dropped || IsTombstone(p.ID) {
			continue
		}
		name := b.quickName(g.GuildID, p.ID)
		if p.Seed > 0 {
			name += fmt.Sprintf(" · seed %d", p.Seed)
		}
		if low != "" && !strings.Contains(strings.ToLower(name), low) && !strings.HasPrefix(p.ID, low) {
			continue
		}
		out = append(out, choice(name, p.ID))
	}
	return out
}

// TournamentChoiceName: "Winter Cup · finished · Dec 10".
func TournamentChoiceName(t *Tournament, loc *time.Location) string {
	state := map[string]string{TStateSignup: "sign-ups open", TStateCheckIn: "check-in", TStateRunning: "running",
		TStateFinished: "finished", TStateCancelled: "cancelled"}[t.State]
	return fmt.Sprintf("%s · %s · %s", t.Name, state, t.CreatedAt.In(loc).Format("Jan 2, 2006"))
}

func (b *Bot) tournamentChoices(ctx context.Context, g *GuildConfig, typed string) []*discordgo.ApplicationCommandOptionChoice {
	ts_, err := b.store.GuildTournaments(ctx, g.GuildID, 50)
	if err != nil {
		return nil
	}
	low := strings.ToLower(typed)
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, t := range ts_ {
		name := TournamentChoiceName(t, b.zone())
		if low != "" && !strings.Contains(strings.ToLower(name), low) {
			continue
		}
		out = append(out, choice(name, strconv.FormatInt(t.ID, 10)))
	}
	return out
}

func (b *Bot) unlinkChoices(ctx context.Context, user, typed string) []*discordgo.ApplicationCommandOptionChoice {
	ps := b.autocompleteProfiles(ctx, user)
	low := strings.ToLower(strings.ReplaceAll(typed, " ", ""))
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, p := range ps {
		if p.FriendCode == "" {
			continue
		}
		name := fmtFC(p.FriendCode)
		if n := strings.TrimSpace(p.Name); n != "" {
			name = n + " · " + name
		}
		if low != "" && !strings.Contains(strings.ToLower(strings.ReplaceAll(name, " ", "")), low) {
			continue
		}
		out = append(out, choice(name, p.FriendCode))
	}
	return out
}

// UnlinkPlayerChoices: a player's games (from unlinkChoices) for /mod unlink-player, then "All their games (N)" when
// they have more than one (batch 55, U26). typed narrows the list; "all" is offered while it matches what is typed.
func UnlinkPlayerChoices(games []*discordgo.ApplicationCommandOptionChoice, typed string) []*discordgo.ApplicationCommandOptionChoice {
	out := games
	if len(games) > 1 {
		if len(out) > 24 {
			out = out[:24]
		}
		out = append(out, choice(fmt.Sprintf("All their games (%d)", len(games)), unlinkAll))
	} else if len(games) == 0 && typed != "" && strings.HasPrefix(unlinkAll, strings.ToLower(strings.TrimSpace(typed))) {
		out = append(out, choice("All their games", unlinkAll))
	}
	return out
}

// acKeep: how old a cached autocomplete answer may be when the game server doesn't answer in time (batch 31).
const acKeep = 10 * time.Minute

// acProfileCache: each player's own linked profiles as autocomplete last got them (/code ign, /settings unlink).
// The game server is asked every time (an unlink shows at once); when it doesn't answer within pickerTimeout the last
// list (up to acKeep old) is offered instead of none (batch 31: Discord drops an autocomplete answer after 3 s).
type acProfileCache struct {
	mu sync.Mutex
	m  map[string]acProfiles
}

type acProfiles struct {
	ps []Profile
	at time.Time
}

// autocompleteProfiles: user's linked profiles for autocomplete (ctx bounds the game server), nil when unknown.
func (b *Bot) autocompleteProfiles(ctx context.Context, user string) []Profile {
	ps, err := b.api.Profiles(ctx, user)
	c := &b.acProf
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		if c.m == nil || len(c.m) > 5000 {
			c.m = map[string]acProfiles{}
		}
		c.m[user] = acProfiles{ps: ps, at: time.Now()}
		return ps
	}
	if e, ok := c.m[user]; ok && time.Since(e.at) < acKeep {
		return e.ps
	}
	return nil
}

// pickedTournament: the tournament a "tournament" option names (its id, as the picker sends it) in this server;
// nil (no error) when the option is empty. A name typed by hand matches this server's newest tournament of that name.
func (b *Bot) pickedTournament(ctx context.Context, g *GuildConfig, raw string) (*Tournament, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if t, err := b.store.Tournament(ctx, id); err == nil && t.GuildID == g.GuildID {
			return t, nil
		}
	}
	ts_, err := b.store.GuildTournaments(ctx, g.GuildID, 200)
	if err != nil {
		return nil, err
	}
	for _, t := range ts_ {
		if strings.EqualFold(strings.TrimSpace(t.Name), raw) {
			return t, nil
		}
	}
	return nil, errNoSuchTournament
}

// optPlayerID: a player picked by the forfeit picker (a Discord id), typed as a mention, or a user option.
func optPlayerID(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	if id := optUserID(opts, name); id != "" {
		return id
	}
	s := strings.TrimSpace(optString(opts, name))
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "<@"), "!"), ">")
	if s != "" && len(s) <= 20 && strings.Trim(s, "0123456789") == "" {
		return s
	}
	return ""
}

// tournamentPickOption: "tournament" (a past or current tournament of this server; default the newest).
var tournamentPickOption = &discordgo.ApplicationCommandOption{Type: discordgo.ApplicationCommandOptionString, Name: "tournament",
	Description: "Which tournament (default: the newest here)", Autocomplete: true}
