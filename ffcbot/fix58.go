package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 58 (owner-approved "Do now" items of the 2026-12-17 audit: U12 with M24 and WR-M39, M20, U7): mods fix a
// score with buttons.
//
//   - U12 + M24: the mods' who-won card, the same card players use but with names: [Nate won] [Tyra won] [Draw] /
//     [Didn't finish] [Add exact score] and the tier select. Picking a winner keeps a reported score with that winner
//     (so "only the tier is wrong" is: pick the tier, then the same winner); [Add exact score] opens a form with
//     "Nate's wins / Tyra's wins / Draws". Every pick goes to the usual fix-score preview (the rating effect,
//     [Yes, change it] [Don't change it]); Yes runs applySetScore: logged with Undo (modAct). Opened by
//     `/mod match fix-score match:` without numbers (the typed numbers still work), Mod tools → Fix a score, the
//     message Apps menu "Fix this match" (M20) and the dashboard's Decide score answer ([Another score]).
//   - U12 for "Add a missed match": `/mod match enter a: b:` without numbers opens the same card for the two players
//     (no Didn't finish: there is nothing to add then); a pick asks first ("Add match: Nate 1–0 Tyra …?") and Yes adds
//     it as the typed command does. WR-M39: the time option also reads "yesterday 9pm" and "2 hours ago" (when.go).
//   - M20: hold or right-click a battle post (or its result) → Apps → "Fix this match" (hidden from non-mods like
//     /mod; refused for them anyway), the card for that match. Never on the mod's own match.
//   - U7: a server with a Mod dashboard post gets no per-match mod-queue post any more (the dashboard lists every
//     disagreement); its 48-hour reminder points to the dashboard. Mod-queue posts made before keep their buttons.
//
// Every component carries the mod who opened it (re-checked: "That button isn't yours.") and is for mods only
// (CanModerate, on every press).
//
//	x58:w:<match>:<pick>:<tier>:<mod>   a pick on the fix card (a, b, d = draw, n = didn't finish, e = exact score form)
//	x58:t:<match>:<mod>                  the fix card's tier select
//	x58:f:<match>:<tier>:<mod>           the exact score form
//	x58:o:<match>:<mod>                  open the fix card (the dashboard's Decide score answer)
//	x58:c:<match>:<mod>                  Cancel the match: the cancel preview
//	x58:n:<key>:<pick>:<tier>:<mod>      a pick on the add card (a, b, d, e); key = the waiting add (in memory)
//	x58:nt:<key>:<mod>                   the add card's tier select
//	x58:nf:<key>:<tier>:<mod>            the add card's exact score form
//	x58:ny:<key>:<mod>, x58:nk:<mod>     Yes, add it / Don't add it

const b58Prefix = "x58:"

// FixMatchMenu: the message Apps menu item for mods (M20).
const FixMatchMenu = "Fix this match"

const (
	fixA     = "a"
	fixB     = "b"
	fixDraw  = "d"
	fixDNF   = "n"
	fixExact = "e"
)

// NotMatchPostText: "Fix this match" used on a message that isn't a match post.
const NotMatchPostText = "That isn't a match post. Use **Fix this match** on a match post or its result."

// enterTTL: how long an add card can be used (its players and time are kept in memory only).
const enterTTL = 15 * time.Minute

// enterReq: a waiting "Add a match" card.
type enterReq struct {
	A, B, Mod, Guild string
	At, Made         time.Time
	Claim            string // set by a pick, used by Yes
}

// b58State: the waiting add cards (lost on a restart: the card then says it's out of date).
type b58State struct {
	mu     sync.Mutex
	seq    int64
	enters map[int64]*enterReq
}

func (s *b58State) add(r *enterReq, now time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enters == nil {
		s.enters = map[int64]*enterReq{}
	}
	for k, e := range s.enters {
		if now.Sub(e.Made) > enterTTL {
			delete(s.enters, k)
		}
	}
	s.seq++
	s.enters[s.seq] = r
	return s.seq
}

// get: a copy of waiting add key of mod (ok=false: unknown, someone else's or too old).
func (s *b58State) get(key int64, mod string, now time.Time) (enterReq, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.enters[key]
	if e == nil || e.Mod != mod || now.Sub(e.Made) > enterTTL {
		return enterReq{}, false
	}
	return *e, true
}

func (s *b58State) setClaim(key int64, claim string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.enters[key]; e != nil {
		e.Claim = claim
	}
}

// take: waiting add key of mod, removed (the first Yes wins; a second press finds nothing).
func (s *b58State) take(key int64, mod string, now time.Time) (enterReq, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.enters[key]
	if e == nil || e.Mod != mod || e.Claim == "" {
		return enterReq{}, false
	}
	delete(s.enters, key)
	if now.Sub(e.Made) > enterTTL {
		return enterReq{}, false
	}
	return *e, true
}

// namesScore: "Nate 3–1 Tyra" (", 1 draw"), names as plain text.
func namesScore(nameA, nameB string, sc Score) string {
	t := fmt.Sprintf("%s %d–%d %s", nameA, sc.A, sc.B, nameB)
	if sc.D > 0 {
		t += ", " + plural(sc.D, "draw", "draws")
	}
	return t
}

// fixNowLine: what match m has now, for the fix card.
func fixNowLine(m *Match, nameA, nameB string) string {
	r := m.Report
	switch r.State {
	case StateFinal:
		if sc, ok := ParseClaim(r.Outcome); ok {
			return "Now: " + namesScore(nameA, nameB, sc) + " · " + TierName(ClaimTier(r.Outcome)) + "."
		}
		if m.Report.takenOut() {
			return "Now: it doesn't count."
		}
		return "Now: it didn't finish."
	case StateExpired:
		return "Now: dropped: nobody answered."
	case StateDisputed:
		if r.DisputedBy != "" {
			return "Now: a player says this score is wrong: " + namesScoreOf(r.ClaimA, nameA, nameB) + "."
		}
		return "Now: the players' scores differ."
	}
	return "Now: not final yet."
}

// namesScoreOf: a claim as namesScore shows it.
func namesScoreOf(claim, nameA, nameB string) string {
	sc, ok := ParseClaim(claim)
	if !ok {
		return "didn't finish"
	}
	return namesScore(nameA, nameB, sc)
}

func tierLine(tier string) string {
	if tier == "" {
		return "Tier: none (pick one below if they played a tier)"
	}
	return "Tier: **" + TierName(tier) + "**"
}

// ModFixCard: the mods' who-won card for match m (U12), with tier selected ("" = none). Names are plain text.
func ModFixCard(m *Match, nameA, nameB, tier, mod string) (string, []discordgo.MessageComponent) {
	btn := func(lbl, pick string, style discordgo.ButtonStyle) discordgo.MessageComponent {
		return discordgo.Button{Label: label(lbl), Style: style, CustomID: fmt.Sprintf("%sw:%d:%s:%s:%s", b58Prefix, m.ID, pick, tierCode(tier), mod)}
	}
	if m.TID != 0 { // a tournament battle has no tier (like the players' card)
		tier = ""
	}
	text := fmt.Sprintf("**Fix match #%d: %s vs %s**\n%s\nWho won? %s\n-# Only the tier is wrong? Pick the tier, then the same winner: the score stays.",
		m.ID, nameA, nameB, fixNowLine(m, nameA, nameB), tierLine(tier))
	if m.TID != 0 {
		text = fmt.Sprintf("**Fix match #%d: %s vs %s**\n%s\nWho won? It's a tournament battle: its set result is updated too, and later sets follow.",
			m.ID, nameA, nameB, fixNowLine(m, nameA, nameB))
	}
	comps := []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			btn(truncRunes(nameA, 30)+" won", fixA, discordgo.SuccessButton),
			btn(truncRunes(nameB, 30)+" won", fixB, discordgo.PrimaryButton),
			btn("Draw", fixDraw, discordgo.SecondaryButton),
		}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			btn("Didn't finish", fixDNF, discordgo.SecondaryButton),
			btn("Add exact score", fixExact, discordgo.SecondaryButton),
		}},
	}
	if m.TID != 0 {
		return text, comps
	}
	return text, append(comps, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
		CustomID: fmt.Sprintf("%st:%d:%s", b58Prefix, m.ID, mod), Placeholder: "Tier (optional)", Options: TierSelectOptions(tier)}}})
}

// ModFixClaim: the claim (A/B frame, no tier) a pick on the fix card sets. A winner pick keeps the battle counts of
// the result, or of a player's report, that names the same winner (M24: change the tier without retyping the score);
// otherwise 1–0, 0–1 or one draw (the rating only uses who won more). ok=false for an unknown pick.
func ModFixClaim(m *Match, pick string) (string, bool) {
	var sc Score
	switch pick {
	case fixA:
		sc = Score{A: 1}
	case fixB:
		sc = Score{B: 1}
	case fixDraw:
		sc = Score{D: 1}
	case fixDNF:
		return ClaimDNF, true
	default:
		return "", false
	}
	claim := sc.Claim()
	for _, c := range []string{m.Report.Outcome, m.Report.ClaimA, m.Report.ClaimB} {
		if s, ok := ParseClaim(c); ok && SameWinner(claim, c) {
			return s.Claim(), true
		}
	}
	return claim, true
}

// exactForm: the exact score form ("Nate's wins / Tyra's wins / Draws"), prefilled with sc when it has battles.
func exactForm(customID, title, nameA, nameB string, sc Score) *discordgo.InteractionResponseData {
	field := func(id, text string, n int, required bool) discordgo.MessageComponent {
		v := ""
		if sc.Total() > 0 {
			v = strconv.Itoa(n)
		}
		return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.TextInput{CustomID: id, Label: truncRunes(text, 45),
			Style: discordgo.TextInputShort, Required: required, MaxLength: 2, Placeholder: "0", Value: v}}}
	}
	return &discordgo.InteractionResponseData{CustomID: customID, Title: truncRunes(title, 45),
		Components: []discordgo.MessageComponent{field("a", truncRunes(nameA, 30)+"'s wins", sc.A, true),
			field("b", truncRunes(nameB, 30)+"'s wins", sc.B, true), field("d", "Draws (empty = 0)", sc.D, false)}}
}

// fixCardRefusal: why mod can't fix match m from a card ("" = they can).
func (b *Bot) fixCardRefusal(m *Match, mod string) string {
	if PlayedIn(mod, m.A, m.B) {
		return OwnMatchText
	}
	cp := *m
	if !cp.Report.SetScore(ClaimDNF, mod, b.now()) {
		return SetScoreRefusedText
	}
	return ""
}

// showFixCard answers i (privately: in place on a private message, else a new one) with the fix card for match id.
// tier nil = the match's own tier (FixTier).
func (b *Bot) showFixCard(i *discordgo.InteractionCreate, id int64, tier *string) {
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't read the matches. Try again.")
		return
	}
	ctx, cancel := b.ctx()
	m, err := b.store.Match(ctx, id)
	cancel()
	if err != nil {
		b.replyEphemeral(i, "That match can't be found.")
		return
	}
	mod := i.Member.User.ID
	if msg := b.fixCardRefusal(m, mod); msg != "" {
		b.replyEphemeral(i, msg)
		return
	}
	t := FixTier(m, "")
	if tier != nil {
		t = *tier
	}
	text, comps := ModFixCard(m, escapeName(b.quickName(i.GuildID, m.A)), escapeName(b.quickName(i.GuildID, m.B)), t, mod)
	if canVoidNow(m, b.now()) { // under Didn't finish and Add exact score
		row := comps[1].(discordgo.ActionsRow)
		row.Components = append(row.Components, discordgo.Button{Label: "Cancel the match", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%sc:%d:%s", b58Prefix, m.ID, mod)})
		comps[1] = row
	}
	b.respondComps(i, text, comps)
}

// fixPick: a pick on the fix card: the exact score form, or the usual fix-score preview in place of the card.
func (b *Bot) fixPick(i *discordgo.InteractionCreate, g *GuildConfig, id int64, pick, tier string) {
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't read the matches. Try again.")
		return
	}
	ctx, cancel := b.ctx()
	m, err := b.store.Match(ctx, id)
	cancel()
	if err != nil {
		b.replyEphemeral(i, "That match can't be found.")
		return
	}
	if msg := b.fixCardRefusal(m, i.Member.User.ID); msg != "" {
		b.replyEphemeral(i, msg)
		return
	}
	if pick == fixExact {
		sc, _ := ParseClaim(m.Report.Outcome)
		form := exactForm(fmt.Sprintf("%sf:%d:%s:%s", b58Prefix, id, tierCode(tier), i.Member.User.ID), fmt.Sprintf("Match #%d: the exact score", id),
			b.quickName(i.GuildID, m.A), b.quickName(i.GuildID, m.B), sc)
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: form}); err != nil {
			log.Printf("fix exact form: %v", err)
		}
		return
	}
	if m.TID != 0 {
		tier = ""
	}
	claim, ok := ModFixClaim(m, pick)
	if !ok {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.ackUpdate(i)
	b.previewCorrectionTier(i, g, CorrSetScore, id, claim, tierCode(tier)) // checks again; Yes = applySetScore (modAct)
}

// exactFromForm: the three numbers of a submitted exact score form, or the refusal text.
func exactFromForm(i *discordgo.InteractionCreate) (Score, string) {
	if i.Type != discordgo.InteractionModalSubmit {
		return Score{}, StaleButtonText
	}
	d := i.ModalSubmitData()
	sc, ok := ParseFixForm(formValue(d, "a"), formValue(d, "b"), formValue(d, "d"))
	if !ok {
		return Score{}, fmt.Sprintf("Type numbers from 0 to %d, at least one battle.", MaxPerField)
	}
	return sc, ""
}

// MatchIDByMessage: the match a bot post (battle post or mod-queue post) belongs to.
func (s *Store) MatchIDByMessage(ctx context.Context, messageID string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT match_id FROM posts WHERE message_id = $1 ORDER BY match_id DESC LIMIT 1`, messageID).Scan(&id)
	return id, err
}

// schema58: finding a match by its post (M20). Additive and idempotent.
const schema58 = `
CREATE INDEX IF NOT EXISTS posts_message_idx ON posts (message_id);
`

// onFixMenu: the message Apps menu "Fix this match" (M20): mods only; the fix card for the post's match.
func (b *Bot) onFixMenu(i *discordgo.InteractionCreate, g *GuildConfig, target string) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if b.store == nil || target == "" {
		b.replyEphemeral(i, NotMatchPostText)
		return
	}
	ctx, cancel := b.ctx()
	id, err := b.store.MatchIDByMessage(ctx, target)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		b.replyEphemeral(i, NotMatchPostText)
		return
	}
	if err != nil {
		b.replyEphemeral(i, "Couldn't read the matches. Try again.")
		return
	}
	b.showFixCard(i, id, nil)
}

// ---------------------------------------------------------------- Add a missed match (U12, enter)

// EnterCard: the who-won card for adding a match of a and bID played at (no Didn't finish).
func EnterCard(key int64, nameA, nameB string, at time.Time, tier, mod string) (string, []discordgo.MessageComponent) {
	btn := func(lbl, pick string, style discordgo.ButtonStyle) discordgo.MessageComponent {
		return discordgo.Button{Label: label(lbl), Style: style, CustomID: fmt.Sprintf("%sn:%d:%s:%s:%s", b58Prefix, key, pick, tierCode(tier), mod)}
	}
	text := fmt.Sprintf("**Add a match: %s vs %s**\nPlayed %s. Who won? %s\n-# Optional: the exact score with **Add exact score**.",
		nameA, nameB, ts(at, "f"), tierLine(tier))
	return text, []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			btn(truncRunes(nameA, 30)+" won", fixA, discordgo.SuccessButton),
			btn(truncRunes(nameB, 30)+" won", fixB, discordgo.PrimaryButton),
			btn("Draw", fixDraw, discordgo.SecondaryButton),
		}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{btn("Add exact score", fixExact, discordgo.SecondaryButton)}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu,
			CustomID: fmt.Sprintf("%snt:%d:%s", b58Prefix, key, mod), Placeholder: "Tier (optional)", Options: TierSelectOptions(tier)}}},
	}
}

// EnterPrompt: "Add match: Nate 1–0 Tyra (A tier), played …?" with [Yes, add it] [Don't add it].
func EnterPrompt(key int64, nameA, nameB string, at time.Time, claim, mod string) (string, []discordgo.MessageComponent) {
	sc, _ := ParseClaim(claim)
	tn := ""
	if t := ClaimTier(claim); t != "" {
		tn = " (" + TierName(t) + ")"
	}
	text := fmt.Sprintf("**Add match: %s%s, played %s?**\nIt's rated at once and posted like any match.\nNothing changes until you select **Yes**.",
		namesScore(nameA, nameB, sc), tn, ts(at, "f"))
	return text, confirmRow("Yes, add it", discordgo.SuccessButton, fmt.Sprintf("%sny:%d:%s", b58Prefix, key, mod), "Don't add it", b58Prefix+"nk:"+mod)
}

// startEnterCard: /mod match enter without numbers: the add card (players and own match checked already).
func (b *Bot) startEnterCard(i *discordgo.InteractionCreate, g *GuildConfig, a, bID string, at time.Time, tier string) {
	mod := i.Member.User.ID
	if b.now().Sub(at) > EnterMaxAge { // as enterMatch, before the mod has picked anything
		b.replyEphemeral(i, EnterTooOldText)
		return
	}
	ctx, cancel := b.ctx()
	no := b.enterCasual(ctx, a, bID, at)
	if no == "" {
		no = b.enterTwice(ctx, a, bID, at)
	}
	cancel()
	if no != "" {
		b.replyEphemeral(i, no)
		return
	}
	key := b.b58.add(&enterReq{A: a, B: bID, Mod: mod, Guild: g.GuildID, At: at, Made: b.now()}, b.now())
	text, comps := EnterCard(key, escapeName(b.quickName(i.GuildID, a)), escapeName(b.quickName(i.GuildID, bID)), at, tier, mod)
	b.respondComps(i, text, comps)
}

// enterPick: a pick on the add card (or its exact score form, sc set): the prompt.
func (b *Bot) enterPick(i *discordgo.InteractionCreate, key int64, pick, tier string, sc *Score) {
	mod := i.Member.User.ID
	r, ok := b.b58.get(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleButtonText+" Run `/mod match enter` again.")
		return
	}
	nameA, nameB := b.quickName(i.GuildID, r.A), b.quickName(i.GuildID, r.B)
	if sc == nil && pick == fixExact {
		form := exactForm(fmt.Sprintf("%snf:%d:%s:%s", b58Prefix, key, tierCode(tier), mod), "The exact score", nameA, nameB, Score{})
		if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseModal, Data: form}); err != nil {
			log.Printf("enter exact form: %v", err)
		}
		return
	}
	var s Score
	switch {
	case sc != nil:
		s = *sc
	case pick == fixA:
		s = Score{A: 1}
	case pick == fixB:
		s = Score{B: 1}
	case pick == fixDraw:
		s = Score{D: 1}
	default:
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	claim := ClaimWithTier(s.Claim(), tier)
	b.b58.setClaim(key, claim)
	text, comps := EnterPrompt(key, escapeName(nameA), escapeName(nameB), r.At, claim, mod)
	b.respondComps(i, text, comps)
}

// enterYes: Yes, add it: the match is added as `/mod match enter` with numbers does (first press only).
func (b *Bot) enterYes(i *discordgo.InteractionCreate, g *GuildConfig, key int64) {
	mod := i.Member.User.ID
	r, ok := b.b58.take(key, mod, b.now())
	if !ok {
		b.replyEphemeral(i, StaleButtonText+" Run `/mod match enter` again.")
		return
	}
	if PlayedIn(mod, r.A, r.B) {
		b.replyEphemeral(i, OwnMatchText)
		return
	}
	sc, _ := ParseClaim(r.Claim)
	b.ackUpdate(i)
	b.replaceComponentMessage(i, b.enterMatch(mod, g, r.A, r.B, sc, ClaimTier(r.Claim), r.At))
}

// ---------------------------------------------------------------- components

// onB58Component: every batch 58 button, menu and form (custom id "x58:…").
func (b *Bot) onB58Component(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	parts := strings.Split(strings.TrimPrefix(id, b58Prefix), ":")
	user := i.Member.User.ID
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	want := map[string]int{"w": 5, "t": 3, "f": 4, "o": 3, "c": 3, "n": 5, "nt": 3, "nf": 4, "ny": 3, "nk": 2}
	n, ok := want[parts[0]]
	if !ok || len(parts) != n {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if parts[len(parts)-1] != user {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	num, err := strconv.ParseInt(parts[1], 10, 64)
	if parts[0] != "nk" && (err != nil || num == 0) {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	tierAt := func(k int) (string, bool) {
		return parseTierCode(parts[k])
	}
	switch parts[0] {
	case "w":
		tier, ok := tierAt(3)
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.fixPick(i, g, num, parts[2], tier)
	case "t":
		tier, ok := parseTierCode(pickedValue(i))
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.showFixCard(i, num, &tier)
	case "f":
		tier, ok := tierAt(2)
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		sc, msg := exactFromForm(i)
		if msg != "" {
			b.replyEphemeral(i, msg)
			return
		}
		b.deferPrivate(i)
		b.previewCorrectionTier(i, g, CorrSetScore, num, sc.Claim(), tierCode(tier))
	case "o":
		b.showFixCard(i, num, nil)
	case "c":
		b.deferPrivate(i)
		b.previewCorrection(i, g, CorrVoid, num, "")
	case "n":
		tier, ok := tierAt(3)
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.enterPick(i, num, parts[2], tier, nil)
	case "nt":
		tier, ok := parseTierCode(pickedValue(i))
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		r, ok := b.b58.get(num, user, b.now())
		if !ok {
			b.replyEphemeral(i, StaleButtonText+" Run `/mod match enter` again.")
			return
		}
		text, comps := EnterCard(num, escapeName(b.quickName(i.GuildID, r.A)), escapeName(b.quickName(i.GuildID, r.B)), r.At, tier, user)
		b.respondComps(i, text, comps)
	case "nf":
		tier, ok := tierAt(2)
		if !ok {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		sc, msg := exactFromForm(i)
		if msg != "" {
			b.replyEphemeral(i, msg)
			return
		}
		b.enterPick(i, num, fixExact, tier, &sc)
	case "ny":
		b.enterYes(i, g, num)
	case "nk":
		b.ackUpdate(i)
		b.replaceComponentMessage(i, "Nothing was added.")
	}
}

// ---------------------------------------------------------------- U7: disagreements on the dashboard

// hasDashboard: server gid has a Mod dashboard post (its disagreements are decided there, U7).
func (b *Bot) hasDashboard(ctx context.Context, gid string) bool {
	if b.store == nil {
		return false
	}
	ch, err := b.store.Meta(ctx, "dashboard_channel:"+gid)
	return err == nil && ch != ""
}

// DisputeReminderText: the 48-hour reminder in a mod queue; with a dashboard it points there (U7).
func DisputeReminderText(m *Match, dashboard bool) string {
	t := iconPrefix("ui_timer") + fmt.Sprintf("Match `#%d` (%s vs %s): the score has waited over 48 hours for a mod.",
		m.ID, mention(m.A), mention(m.B))
	if dashboard {
		t += " Select **Decide score** on the **Mod dashboard**."
	}
	return t
}

// AnotherScoreRow: under the dashboard's Decide score answer: the fix card for any other score.
func AnotherScoreRow(id int64, mod string) discordgo.MessageComponent {
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: "Another score",
		Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%so:%d:%s", b58Prefix, id, mod)}}}
}

// hasOpt: the command was given option name.
func hasOpt(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) bool {
	for _, o := range opts {
		if o.Name == name {
			return true
		}
	}
	return false
}
