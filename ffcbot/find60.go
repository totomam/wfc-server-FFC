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
	"github.com/jackc/pgx/v5/pgconn"
)

// Batch 60: finding battles (2026-12-17 audit, RECOMMENDATIONS.md "Batch 60"; FEATURES.md P3, P8, P9, P12, P46;
// WORDING_UX.md W74, W76). The bot never DMs; every answer to a player is private, except the challenge post (one
// ping, only the challenged player) and the score reminder (one ping, only the player who hasn't answered).
//
//   - P8, challenge a player: from a member's Apps menu ("Challenge to a battle"), their /profile (private reply),
//     the board's "Challenge someone looking…" select, or [Challenge someone] after linking. A private card (tier
//     select, [Send challenge] [Don't send]); Send posts "**Nate** challenges @Tyra to a battle (A tier)!" with
//     [Accept] [Not now] in the board channel (else the battle channel) of Tyra's home server, pinging only Tyra.
//     Only players on the Looking for a battle board or with battle pings on (in their home server) can be
//     challenged, never a player hidden from leaderboards. Limits: one open challenge per player, sent or received;
//     10 minutes between two challenges sent and between two received; after Not now, the same player waits 24
//     hours. A challenge lasts 15 minutes. Accept (only the challenged player; ids checked again on each press)
//     shows both friend codes privately and pings the challenger once under the post; [Friend codes] on the post
//     shows them to either player. Not now pings nobody.
//   - P9: after joining the board, [30 min] [1 hour] [2 hours] set how long you stay (from now).
//   - P12: an empty board says when most players are usually on (the weekly post's hours, as Discord times).
//   - P3: when only one player has reported and the score becomes final in about 6 hours, one reply under the
//     battle post in the silent player's home server pings only them (once per match).
//   - WR-W76: a battle ping that can't be posted tells the player and the mods (one mod-log line per server in 6
//     hours, the same for the Battle pings button).

const (
	b60Prefix          = "x60:"
	ChallengeMenu      = "Challenge to a battle"
	ChallengeFor       = 15 * time.Minute
	ChallengeGap       = 10 * time.Minute // between two challenges a player sends, and two they receive
	ChallengeNoWait    = 24 * time.Hour   // after Not now, before the same player may challenge again
	pingWarnEvery      = 6 * time.Hour
	challengeAnyTier   = "any"
	challengeMaxGames  = 2
	ChallengeStateOpen = "open"
)

// LFBStays: the stay choices after joining the board (P9), in minutes.
var LFBStays = []int{30, 60, 120}

const schema60 = `
-- 2026-12-17 batch 60 (P8): challenges. Short-lived; /forget-me deletes a player's rows, a transfer moves them.
CREATE TABLE IF NOT EXISTS challenges (
	id bigserial PRIMARY KEY,
	guild_id text NOT NULL,
	channel_id text NOT NULL DEFAULT '',
	message_id text NOT NULL DEFAULT '',
	from_id text NOT NULL,
	to_id text NOT NULL,
	tier text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL,
	expires_at timestamptz NOT NULL,
	state text NOT NULL DEFAULT 'open',
	answered_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS challenges_open_from ON challenges (from_id) WHERE state = 'open';
CREATE UNIQUE INDEX IF NOT EXISTS challenges_open_to ON challenges (to_id) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS challenges_from_idx ON challenges (from_id, created_at);
CREATE INDEX IF NOT EXISTS challenges_to_idx ON challenges (to_id, created_at);
-- P9: how long a board entry stays (minutes), kept when the tier changes.
ALTER TABLE lfb_entries ADD COLUMN IF NOT EXISTS stay_min int NOT NULL DEFAULT 30;
-- P3: the one reminder ping for a missing score was sent.
ALTER TABLE matches ADD COLUMN IF NOT EXISTS score_ping boolean NOT NULL DEFAULT false;
`

func init() {
	commands = append(commands, &discordgo.ApplicationCommand{Type: discordgo.UserApplicationCommand, Name: ChallengeMenu})
	// /forget-me deletes a player's challenges (the posts are deleted first, dropChallengePosts); a transfer moves them.
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if forget {
			_, err := tx.Exec(ctx, `DELETE FROM challenges WHERE from_id = $1 OR to_id = $1`, from)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE challenges SET state = 'expired' WHERE state = 'open' AND (from_id = $1 OR to_id = $1)`, from); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE challenges SET from_id = CASE WHEN from_id = $1 THEN $2 ELSE from_id END,
			to_id = CASE WHEN to_id = $1 THEN $2 ELSE to_id END WHERE from_id = $1 OR to_id = $1`, from, to)
		return err
	})
}

type b60State struct {
	mu sync.Mutex // one challenge sent at a time (the checks and the insert)
}

// ---------------------------------------------------------------- store

// Challenge is one challenges row.
type Challenge struct {
	ID                   int64
	GuildID, ChannelID   string
	MessageID            string
	From, To, Tier       string
	CreatedAt, ExpiresAt time.Time
	State                string
}

const challengeCols = `id, guild_id, channel_id, message_id, from_id, to_id, tier, created_at, expires_at, state`

func scanChallenges(rows pgx.Rows) ([]Challenge, error) {
	defer rows.Close()
	var out []Challenge
	for rows.Next() {
		var c Challenge
		if err := rows.Scan(&c.ID, &c.GuildID, &c.ChannelID, &c.MessageID, &c.From, &c.To, &c.Tier, &c.CreatedAt, &c.ExpiresAt, &c.State); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// errChallengeBusy: one of the two players already has an open challenge (the database's unique index said so).
var errChallengeBusy = errors.New("challenge already open")

// CreateChallenge stores a new open challenge (c.ID is set).
func (s *Store) CreateChallenge(ctx context.Context, c *Challenge) error {
	err := s.pool.QueryRow(ctx, `INSERT INTO challenges (guild_id, channel_id, from_id, to_id, tier, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, c.GuildID, c.ChannelID, c.From, c.To, c.Tier, c.CreatedAt, c.ExpiresAt).Scan(&c.ID)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errChallengeBusy
	}
	c.State = ChallengeStateOpen
	return err
}

// SetChallengePost stores where a challenge was posted.
func (s *Store) SetChallengePost(ctx context.Context, id int64, ch, msg string) error {
	_, err := s.pool.Exec(ctx, `UPDATE challenges SET channel_id = $2, message_id = $3 WHERE id = $1`, id, ch, msg)
	return err
}

// DeleteChallenge drops a challenge whose post couldn't be sent.
func (s *Store) DeleteChallenge(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM challenges WHERE id = $1`, id)
	return err
}

// ChallengeByID: one challenge (ok false when there is none).
func (s *Store) ChallengeByID(ctx context.Context, id int64) (Challenge, bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+challengeCols+` FROM challenges WHERE id = $1`, id)
	if err != nil {
		return Challenge{}, false, err
	}
	cs, err := scanChallenges(rows)
	if err != nil || len(cs) == 0 {
		return Challenge{}, false, err
	}
	return cs[0], true, nil
}

// AnswerChallenge sets an open, unexpired challenge to state (accepted / declined); ok false when it wasn't open
// any more (the first answer wins in the database).
func (s *Store) AnswerChallenge(ctx context.Context, id int64, state string, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE challenges SET state = $2, answered_at = $3 WHERE id = $1 AND state = 'open' AND expires_at > $3`,
		id, state, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ExpireChallenges marks the open challenges that ran out at now as expired and returns them.
func (s *Store) ExpireChallenges(ctx context.Context, now time.Time) ([]Challenge, error) {
	rows, err := s.pool.Query(ctx, `UPDATE challenges SET state = 'expired' WHERE state = 'open' AND expires_at <= $1
		RETURNING `+challengeCols, now)
	if err != nil {
		return nil, err
	}
	return scanChallenges(rows)
}

// ChallengesOf: every challenge a player sent or received (newest first).
func (s *Store) ChallengesOf(ctx context.Context, id string) ([]Challenge, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+challengeCols+` FROM challenges WHERE from_id = $1 OR to_id = $1 ORDER BY created_at DESC`, id)
	if err != nil {
		return nil, err
	}
	return scanChallenges(rows)
}

// ChallengeLimits: what the limits look at for a challenge from a to b at now.
type ChallengeLimits struct {
	OpenFrom   *Challenge // a's open challenge (sent or received)
	OpenTo     *Challenge // b's open challenge (sent or received)
	LastSent   time.Time  // a's newest challenge sent
	LastGot    time.Time  // b's newest challenge received
	DeclinedAt time.Time  // b's newest Not now to a
}

// ChallengeLimitsFor reads the rows the limits need.
func (s *Store) ChallengeLimitsFor(ctx context.Context, a, b string, now time.Time) (ChallengeLimits, error) {
	var l ChallengeLimits
	rows, err := s.pool.Query(ctx, `SELECT `+challengeCols+` FROM challenges WHERE state = 'open' AND expires_at > $2
		AND (from_id = ANY($1) OR to_id = ANY($1)) ORDER BY created_at`, []string{a, b}, now)
	if err != nil {
		return l, err
	}
	open, err := scanChallenges(rows)
	if err != nil {
		return l, err
	}
	for k := range open {
		c := open[k]
		if c.From == a || c.To == a {
			l.OpenFrom = &c
		}
		if c.From == b || c.To == b {
			l.OpenTo = &c
		}
	}
	var sent, got, declined *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT
		(SELECT max(created_at) FROM challenges WHERE from_id = $1),
		(SELECT max(created_at) FROM challenges WHERE to_id = $2),
		(SELECT max(answered_at) FROM challenges WHERE from_id = $1 AND to_id = $2 AND state = 'declined')`, a, b).Scan(&sent, &got, &declined); err != nil {
		return l, err
	}
	if sent != nil {
		l.LastSent = *sent
	}
	if got != nil {
		l.LastGot = *got
	}
	if declined != nil {
		l.DeclinedAt = *declined
	}
	return l, nil
}

// HiddenAmong: which of ids are hidden from leaderboards.
func (s *Store) HiddenAmong(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT discord_id FROM member_settings WHERE hide_board AND discord_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// SetLFBStay: a listed player's stay (P9): expires at now+minutes; ok false when they aren't on the board.
func (s *Store) SetLFBStay(ctx context.Context, id string, minutes int, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE lfb_entries SET stay_min = $2, expires_at = $3 WHERE discord_id = $1 AND expires_at > $4`,
		id, minutes, now.Add(time.Duration(minutes)*time.Minute), now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// LFBStay: a listed player's stay in minutes and when it ends (ok false when they aren't on the board).
func (s *Store) LFBStay(ctx context.Context, id string, now time.Time) (int, time.Time, bool, error) {
	var m int
	var until time.Time
	err := s.pool.QueryRow(ctx, `SELECT stay_min, expires_at FROM lfb_entries WHERE discord_id = $1 AND expires_at > $2`, id, now).Scan(&m, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	return m, until, err == nil, err
}

// ClaimScorePing marks match id's reminder ping as sent; false when it already was (P3: once per match).
func (s *Store) ClaimScorePing(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE matches SET score_ping = true WHERE id = $1 AND NOT score_ping`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ---------------------------------------------------------------- texts and buttons

// ChallengeTierText: the shown tier of a challenge ("" = any tier).
func ChallengeTierText(t string) string {
	if t == "" {
		return "any tier"
	}
	return LFBTierText(t)
}

func validChallengeTier(t string) bool {
	if t == "" {
		return true
	}
	for _, f := range FormatTiers {
		if f == t {
			return true
		}
	}
	return false
}

// ChallengeCard: the challenger's private card: a tier select and [Send challenge] [Don't send].
func ChallengeCard(from, to, toName, tier string) (string, []discordgo.MessageComponent) {
	name := escapeName(toName)
	text := fmt.Sprintf("**Challenge %s to a battle?**\nThey get one ping with **Accept** and **Not now**. Pick a tier, then select **Send challenge**.\n"+
		"-# They have 15 minutes to answer. If they accept, you both see each other's friend codes.", name)
	opts := []discordgo.SelectMenuOption{{Label: "Any tier", Value: challengeAnyTier, Default: tier == ""}}
	for _, t := range FormatTiers {
		opts = append(opts, discordgo.SelectMenuOption{Label: LFBTierText(t), Value: t, Default: tier == t})
	}
	key := tier
	if key == "" {
		key = challengeAnyTier
	}
	return text, []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			CustomID: b60Prefix + "ct:" + from + ":" + to, Placeholder: "Pick a tier", Options: opts}}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Send challenge", Style: discordgo.SuccessButton, CustomID: b60Prefix + "cs:" + from + ":" + to + ":" + key},
			discordgo.Button{Label: "Don't send", Style: discordgo.SecondaryButton, CustomID: b60Prefix + "cx:" + from},
		}},
	}
}

// ChallengePostText: the public post; only the challenged player's mention pings (allowed mentions).
func ChallengePostText(fromName, to, tier string, expires time.Time) string {
	return fmt.Sprintf("**%s** challenges %s to a battle (%s). Answer %s.\n-# **Accept** shows you both friend codes. **Not now** pings nobody.",
		escapeName(fromName), mention(to), ChallengeTierText(tier), ts(expires, "R"))
}

// ChallengeButtons: [Accept] [Not now] under the post.
func ChallengeButtons(id int64) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Accept", Style: discordgo.SuccessButton, CustomID: fmt.Sprintf("%sca:%d", b60Prefix, id)},
		discordgo.Button{Label: "Not now", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%scn:%d", b60Prefix, id)},
	}}}
}

// ChallengeEndText: the post once answered or run out (names only, no pings).
func ChallengeEndText(state, fromName, toName, tier string) string {
	f, t := escapeName(fromName), escapeName(toName)
	switch state {
	case "accepted":
		return fmt.Sprintf("%s**%s** accepted **%s**'s challenge (%s). Add each other's friend code in the game, then battle online.",
			iconPrefix("ui_check"), t, f, ChallengeTierText(tier))
	case "declined":
		return fmt.Sprintf("**%s** challenged **%s** to a battle · not this time.", f, t)
	}
	return fmt.Sprintf("**%s** challenged **%s** to a battle · no answer in time.", f, t)
}

// FriendCodesButton: [Friend codes] on an accepted challenge (only its two players).
func FriendCodesButton(id int64) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Friend codes", Style: discordgo.PrimaryButton, CustomID: fmt.Sprintf("%scf:%d", b60Prefix, id)},
	}}}
}

// gamesLine: "`123456 789012`" or "Toto `…` · Alt `…`" (at most challengeMaxGames).
func gamesLine(ps []Profile) string {
	if len(ps) == 0 {
		return "no linked game"
	}
	if len(ps) == 1 {
		return "`" + fmtFC(ps[0].FriendCode) + "`"
	}
	var parts []string
	for k, p := range ps {
		if k == challengeMaxGames {
			break
		}
		parts = append(parts, escapeName(p.Name)+" `"+fmtFC(p.FriendCode)+"`")
	}
	return strings.Join(parts, " · ")
}

// FriendCodesText: both friend codes for one of the two players (the other one first), each as the player who adds it needs it.
func FriendCodesText(otherName string, other, mine []Profile) string {
	return fmt.Sprintf("**Friend codes.** Add theirs in the game, then battle online.\n**%s**: %s\n**You**: %s",
		escapeName(otherName), gamesLine(profilesFor(mine, other)), gamesLine(profilesFor(other, mine)))
}

// ChallengeRefusedText: someone who can't be challenged (the same words whatever the reason, so no setting shows).
func ChallengeRefusedText(name string) string {
	return "You can't challenge **" + escapeName(name) + "** right now: only players on the Looking for a battle board or with battle pings on. Ask them in the chat."
}

// LFBStayButtons: [30 min] [1 hour] [2 hours] [Stop looking] after joining the board (P9); the current stay is greyed out.
func LFBStayButtons(user string, current int) []discordgo.MessageComponent {
	var row []discordgo.MessageComponent
	for _, m := range LFBStays {
		row = append(row, discordgo.Button{Label: stayLabel(m), Style: discordgo.SecondaryButton, Disabled: m == current,
			CustomID: fmt.Sprintf("%sst:%s:%d", b60Prefix, user, m)})
	}
	return append(buttonRow(row...), buttonRow(discordgo.Button{Label: "Stop looking", Style: discordgo.SecondaryButton, CustomID: lfbPrefix + "off:here"})...)
}

func stayLabel(m int) string {
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m == 60:
		return "1 hour"
	}
	return fmt.Sprintf("%d hours", m/60)
}

func stayWords(m int) string {
	if m < 60 {
		return fmt.Sprintf("%d minutes", m)
	}
	return stayLabel(m)
}

// LFBStayText: the answer after a stay was picked.
func LFBStayText(minutes int, until time.Time) string {
	return iconPrefix("ui_check") + fmt.Sprintf("You're on the board for %s, until %s.\nDone early? Select **Stop looking**. A battle with another linked player also takes you off.",
		stayWords(minutes), ts(until, "t"))
}

// LFBBusyLine: the empty board's hint (P12): "" without enough data.
func LFBBusyLine(busy string) string {
	if busy == "" {
		return ""
	}
	return "Most players are usually on " + busy + "."
}

// ScoreReminderText: the one reminder ping for a missing score (P3).
func ScoreReminderText(m *Match, silent, otherName string) string {
	return fmt.Sprintf("%s your match `#%d` vs **%s** is waiting for your score. Select **Agree** or **Report score** on the post above. Otherwise it becomes final %s.",
		mention(silent), m.ID, escapeName(otherName), ts(m.Report.FirstAt.Add(m.Report.Window()), "R"))
}

// ChallengePickRow: the member pick after [Challenge someone] (P46).
func ChallengePickRow(user string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		MenuType: discordgo.UserSelectMenu, CustomID: b60Prefix + "cu:" + user, Placeholder: "Who do you want to challenge?"}}}}
}

// ChallengeSomeoneButton: [Challenge someone] (anyone may select it; the pick is the presser's own).
func ChallengeSomeoneButton() discordgo.MessageComponent {
	return discordgo.Button{Label: "Challenge someone", Style: discordgo.PrimaryButton, CustomID: b60Prefix + "cp"}
}

// ChallengePlayerButton: [Challenge Tyra] on someone's /profile reply.
func ChallengePlayerButton(target, name string) discordgo.MessageComponent {
	return discordgo.Button{Label: label("Challenge " + plainText(name, "", 60)), Style: discordgo.PrimaryButton, CustomID: b60Prefix + "pc:" + target}
}

// lfbChallengeSelect: the board's "Challenge someone looking…" select (P8): the listed players who can be
// challenged (not hidden from leaderboards), at most 25.
func lfbChallengeSelect(es []LFBEntry, names map[string]string, hidden map[string]bool) []discordgo.MessageComponent {
	var opts []discordgo.SelectMenuOption
	for _, e := range es {
		if hidden[e.DiscordID] || len(opts) == 25 {
			continue
		}
		name := names[e.DiscordID]
		if name == "" {
			name = e.Name
		}
		desc := "any tier"
		if e.Tier != "" {
			desc = e.Tier
		}
		opts = append(opts, discordgo.SelectMenuOption{Label: label(plainText(name, "", 80)), Value: e.DiscordID, Description: label(desc)})
	}
	if len(opts) == 0 {
		return nil
	}
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		CustomID: b60Prefix + "cb", Placeholder: "Challenge someone looking…", Options: opts}}}}
}

// ---------------------------------------------------------------- the board (P8 select, P12 hint)

// lfbView: g's board text, its components and the key lfbPublish compares.
func (b *Bot) lfbView(ctx context.Context, g *GuildConfig, es []LFBEntry, online int) (string, []discordgo.MessageComponent, string) {
	names := map[string]string{}
	var ids []string
	for k, e := range es {
		if k < lfbMaxShown {
			names[e.DiscordID] = b.displayName(g.GuildID, e.DiscordID)
			ids = append(ids, e.DiscordID)
		}
	}
	if b.cfg().RatingModes && b.store != nil {
		es = append([]LFBEntry(nil), es...) // the caller shows the same list in every server
		for k := range es[:min(len(es), lfbMaxShown)] {
			es[k].Ranked = b.isRanked(ctx, es[k].DiscordID)
		}
	}
	busy := ""
	if len(es) == 0 {
		busy = b.busyHours()
	}
	text := LFBBoardTextBusy(es, names, online, busy)
	pings := b.cfg().LFBPings(g)
	comps := LFBButtons(pings)
	hidden := map[string]bool{}
	if b.store != nil && len(ids) > 0 {
		h, err := b.store.HiddenAmong(ctx, ids)
		if err != nil {
			log.Printf("lfb hidden: %v", err)
			h = map[string]bool{}
			for _, id := range ids { // not known: nobody is offered
				h[id] = true
			}
		}
		hidden = h
	}
	sel := lfbChallengeSelect(es[:min(len(es), lfbMaxShown)], names, hidden)
	comps = append(comps, sel...)
	var opt []string
	if len(sel) > 0 {
		for _, o := range sel[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu).Options {
			opt = append(opt, o.Value+"="+o.Label+"="+o.Description)
		}
	}
	return text, comps, lfbKey(text, pings) + "\x00" + strings.Join(opt, ",")
}

// busyHours: the weekly post's busiest two hours as Discord times ("" = not enough data yet).
func (b *Bot) busyHours() string {
	st := &b.online
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded {
		if b.store == nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if !b.loadOnline(ctx) {
			return ""
		}
	}
	if h, ok := BestHour(st.buckets, b.now()); ok {
		return BestTimeLocal(h, b.now())
	}
	return ""
}

// ---------------------------------------------------------------- battle pings broken (W76)

// pingWarn posts text in g's mod log at most once per pingWarnEvery (a broken role would log every press).
func (b *Bot) pingWarn(ctx context.Context, guildID, text string) {
	key := "ping_warn:" + guildID
	now := b.now()
	if last, _ := b.store.Meta(ctx, key); last != "" {
		if t, err := strconv.ParseInt(last, 10, 64); err == nil && now.Sub(time.Unix(t, 0)) < pingWarnEvery {
			return
		}
	}
	_ = b.store.SetMeta(ctx, key, strconv.FormatInt(now.Unix(), 10))
	b.modLog(ctx, guildID, iconPrefix("ui_warn")+text)
}

// PingsBrokenText: what a player sees when battle pings don't work (W76).
const PingsBrokenText = "Battle pings aren't working right now. The mods have been told."

// ---------------------------------------------------------------- P3: one reminder ping for a missing score

// scoreReminderPing: the match's report becomes final in about 6 hours and one player hasn't answered: one reply
// under the battle post in that player's home server pings only them. Once per match (claimed first).
func (b *Bot) scoreReminderPing(ctx context.Context, m *Match) {
	r := m.Report
	if r.State != StateWaiting || r.Mismatch() || (r.ClaimA == ClaimNone) == (r.ClaimB == ClaimNone) {
		return
	}
	silent, other := m.B, m.A
	if r.ClaimA == ClaimNone {
		silent, other = m.A, m.B
	}
	if silent == "" || IsTombstone(silent) {
		return
	}
	home := b.homeOf(ctx, silent)
	posts, err := b.store.Posts(ctx, m.ID)
	if err != nil {
		return
	}
	var post *Post
	for k := range posts {
		if posts[k].Kind == "battle" && posts[k].GuildID == home && posts[k].MessageID != "" {
			post = &posts[k]
		}
	}
	if post == nil {
		return // no post that pings them: nothing to reply under
	}
	if ok, err := b.store.ClaimScorePing(ctx, m.ID); err != nil || !ok {
		return
	}
	_, err = b.postMessage(post.ChannelID, &discordgo.MessageSend{Content: ScoreReminderText(m, silent, b.displayName(home, other)) + b.jaLine(jaPostLines.waiting, silent),
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{silent}},
		Reference:       &discordgo.MessageReference{MessageID: post.MessageID, ChannelID: post.ChannelID, GuildID: home, FailIfNotExists: boolPtr(false)}})
	if err != nil {
		log.Printf("score reminder %d: %v", m.ID, err)
	}
}

func boolPtr(v bool) *bool { return &v }

// ---------------------------------------------------------------- P9: how long you stay on the board

// lfbJoined: the answer after joining (or changing the tier): the text and the stay buttons.
func (b *Bot) lfbJoined(ctx context.Context, user, text string) (string, []discordgo.MessageComponent) {
	m, _, ok, err := b.store.LFBStay(ctx, user, b.now())
	if err != nil || !ok {
		return text, nil
	}
	return text, LFBStayButtons(user, m)
}

func (b *Bot) onLFBStay(i *discordgo.InteractionCreate, rest string) {
	owner, ms, ok := strings.Cut(rest, ":")
	m, err := strconv.Atoi(ms)
	valid := false
	for _, s := range LFBStays {
		valid = valid || s == m
	}
	if !ok || err != nil || !valid || !digitsOnly(owner) {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if owner != i.Member.User.ID {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	now := b.now()
	set, err := b.store.SetLFBStay(ctx, owner, m, now)
	switch {
	case err != nil:
		b.replyEphemeral(i, "Couldn't save that. Try again.")
	case !set:
		_ = b.respondPrivate(i, &discordgo.InteractionResponseData{Content: "You're not on the board any more. Select **I want to battle** to come back.",
			Components: []discordgo.MessageComponent{}})
	default:
		b.lfbDirty()
		_ = b.respondPrivate(i, &discordgo.InteractionResponseData{Content: LFBStayText(m, now.Add(time.Duration(m)*time.Minute)),
			Components: LFBStayButtons(owner, m)})
	}
}

// ---------------------------------------------------------------- P8: challenges

// challengePlace: where a challenge to a player is posted.
type challengePlace struct {
	guild, channel string
}

// linkFirstChallenge: challengeCheck's answer to a challenger without a linked game (refusalButtons adds the button).
var linkFirstChallenge = LinkFirstText("challenge someone")

func refusalButtons(why string) []discordgo.MessageComponent {
	if why == linkFirstChallenge {
		return linkFirstButtons()
	}
	return nil
}

// challengeCard is ChallengeCard with, while the modes are on, whether the match would be rated (nothing when that can't be read).
func (b *Bot) challengeCard(ctx context.Context, from, to, toName, tier string) (string, []discordgo.MessageComponent) {
	text, comps := ChallengeCard(from, to, toName, tier)
	if !b.cfg().RatingModes || b.store == nil {
		return text, comps
	}
	mine, err := b.store.RankedAt(ctx, from, b.now())
	theirs, err2 := b.store.RankedAt(ctx, to, b.now())
	switch {
	case err != nil || err2 != nil:
		log.Printf("challenge card: modes: %v, %v", err, err2)
	case !mine:
		text += " Not rated: you're **Casual**."
	case !theirs:
		text += " Not rated: **" + escapeName(toName) + "** is **Casual**."
	default:
		text += " Rated: you're both **Ranked**."
	}
	return text, comps
}

// lookingSelect: who is on the board now, without user (nil = nobody).
func (b *Bot) lookingSelect(ctx context.Context, g *GuildConfig, user string) []discordgo.MessageComponent {
	if b.store == nil {
		return nil
	}
	all, err := b.store.LFBEntries(ctx, b.now())
	if err != nil {
		log.Printf("challenge someone: %v", err)
		return nil
	}
	var es []LFBEntry
	var ids []string
	names := map[string]string{}
	for _, e := range all {
		if e.DiscordID != user && len(es) < lfbMaxShown {
			es, ids, names[e.DiscordID] = append(es, e), append(ids, e.DiscordID), b.displayName(g.GuildID, e.DiscordID)
		}
	}
	if len(es) == 0 {
		return nil
	}
	hidden, err := b.store.HiddenAmong(ctx, ids)
	if err != nil {
		log.Printf("challenge someone: %v", err)
		return nil
	}
	return lfbChallengeSelect(es, names, hidden)
}

// challengeCheck: whether from may challenge to now (every rule but the timing limits); the refusal otherwise.
func (b *Bot) challengeCheck(ctx context.Context, g *GuildConfig, from, to string) (challengePlace, string) {
	toName := b.displayName(g.GuildID, to)
	if from == to {
		return challengePlace{}, "You can't challenge yourself. Select **I want to battle** on the board instead."
	}
	if to == "" || IsTombstone(to) {
		return challengePlace{}, StaleButtonText
	}
	banned := b.bannedSet(ctx)
	if banned[from] {
		return challengePlace{}, "You can't challenge anyone while your game is banned."
	}
	mine, err := b.api.Profiles(ctx, from)
	if err != nil {
		return challengePlace{}, "The game server didn't answer. Try again in a minute."
	}
	if len(mine) == 0 {
		return challengePlace{}, linkFirstChallenge
	}
	if banned[to] {
		return challengePlace{}, ChallengeRefusedText(toName)
	}
	theirs, err := b.api.Profiles(ctx, to)
	if err != nil {
		return challengePlace{}, "The game server didn't answer. Try again in a minute."
	}
	if len(profilesOf(theirs, to)) == 0 {
		return challengePlace{}, "**" + escapeName(toName) + "** hasn't linked a game yet."
	}
	if st, err := b.store.Settings(ctx, to); err != nil || st.HideBoard {
		return challengePlace{}, ChallengeRefusedText(toName) // hidden from leaderboards: never challengeable
	}
	home := b.homeOf(ctx, to)
	hg := b.guild(home)
	if hg == nil {
		return challengePlace{}, ChallengeRefusedText(toName)
	}
	if !b.challengeable(ctx, hg, to) {
		return challengePlace{}, ChallengeRefusedText(toName)
	}
	if home != g.GuildID && !b.isMember(home, from) {
		return challengePlace{}, "You and **" + escapeName(toName) + "** aren't in the same FFC server, so the bot can't post the challenge where they'd see it."
	}
	ch, _ := b.store.Meta(ctx, "lfb_channel:"+home)
	if ch == "" {
		ch = hg.BattleChannel
	}
	if ch == "" {
		return challengePlace{}, ChallengeRefusedText(toName)
	}
	return challengePlace{guild: home, channel: ch}, ""
}

// challengeable: to is on the board, or has battle pings on in their home server hg.
func (b *Bot) challengeable(ctx context.Context, hg *GuildConfig, to string) bool {
	if es, err := b.store.LFBEntries(ctx, b.now()); err == nil {
		for _, e := range es {
			if e.DiscordID == to {
				return true
			}
		}
	}
	if !b.cfg().LFBPings(hg) {
		return false
	}
	role := b.lfbRole(ctx, hg.GuildID, false)
	if role == "" {
		return false
	}
	mem, err := b.s.GuildMember(hg.GuildID, to)
	if err != nil || mem == nil {
		return false
	}
	for _, r := range mem.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// ChallengeLimitText: the timing limits (one open challenge each; 10 minutes between two sent and two received;
// 24 hours after Not now); "" = allowed.
func ChallengeLimitText(l ChallengeLimits, from, toName string, now time.Time) string {
	name := escapeName(toName)
	switch {
	case l.OpenFrom != nil && l.OpenFrom.From == from:
		return "Your challenge is still waiting for an answer (it ends " + ts(l.OpenFrom.ExpiresAt, "R") + "). One at a time."
	case l.OpenFrom != nil:
		first := "answer that first"
		if o := l.OpenFrom; o.MessageID != "" {
			first = "[" + first + "](" + postLink(Post{GuildID: o.GuildID, ChannelID: o.ChannelID, MessageID: o.MessageID}) + ")"
		}
		return "Someone challenged you: " + first + " (it ends " + ts(l.OpenFrom.ExpiresAt, "R") + ")."
	case !l.DeclinedAt.IsZero() && now.Before(l.DeclinedAt.Add(ChallengeNoWait)):
		return "**" + name + "** said not now. You can challenge them again " + ts(l.DeclinedAt.Add(ChallengeNoWait), "R") + "."
	case !l.LastSent.IsZero() && now.Before(l.LastSent.Add(ChallengeGap)):
		return "You can send another challenge " + ts(l.LastSent.Add(ChallengeGap), "R") + "."
	case l.OpenTo != nil:
		return "**" + name + "** already has a challenge waiting. Try again " + ts(l.OpenTo.ExpiresAt, "R") + "."
	case !l.LastGot.IsZero() && now.Before(l.LastGot.Add(ChallengeGap)):
		return "**" + name + "** was just challenged. Try again " + ts(l.LastGot.Add(ChallengeGap), "R") + "."
	}
	return ""
}

// onChallengeOpen: the challenge card for the presser (from) against to, or why not. The answer is private: a new
// message, or the private message the press was on. pick: the menu to keep under a refusal (nil = none), so another player can be picked.
func (b *Bot) onChallengeOpen(i *discordgo.InteractionCreate, g *GuildConfig, to string, pick []discordgo.MessageComponent) {
	from := i.Member.User.ID
	if !digitsOnly(to) {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	b.challengeTick(ctx)
	if _, why := b.challengeCheck(ctx, g, from, to); why != "" {
		comps := refusalButtons(why)
		if comps == nil {
			comps = pick
		}
		b.editReplyComps(i, why, comps)
		return
	}
	if l, err := b.store.ChallengeLimitsFor(ctx, from, to, b.now()); err == nil {
		if why := ChallengeLimitText(l, from, b.displayName(g.GuildID, to), b.now()); why != "" {
			b.editReplyComps(i, why, nil)
			return
		}
	}
	text, comps := b.challengeCard(ctx, from, to, b.displayName(g.GuildID, to), "")
	b.editReplyComps(i, text, comps)
}

// onChallengeSend: x60:cs:<from>:<to>:<tier>: everything is checked again, then the post goes out.
func (b *Bot) onChallengeSend(i *discordgo.InteractionCreate, g *GuildConfig, parts []string) {
	if len(parts) != 3 || !digitsOnly(parts[0]) || !digitsOnly(parts[1]) {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	from, to, tier := parts[0], parts[1], parts[2]
	if tier == challengeAnyTier {
		tier = ""
	}
	if !validChallengeTier(tier) {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	if from != i.Member.User.ID {
		b.replyEphemeral(i, NotYourButtonText)
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	b.challengeTick(ctx)
	place, why := b.challengeCheck(ctx, g, from, to)
	if why != "" {
		b.editReplyComps(i, why, refusalButtons(why))
		return
	}
	toName := b.displayName(g.GuildID, to)
	b.b60.mu.Lock()
	defer b.b60.mu.Unlock()
	now := b.now()
	l, err := b.store.ChallengeLimitsFor(ctx, from, to, now)
	if err != nil {
		b.editReplyComps(i, "Couldn't save that. Try again.", promptButtons(i))
		return
	}
	if why := ChallengeLimitText(l, from, toName, now); why != "" {
		b.editReplyComps(i, why, nil)
		return
	}
	c := &Challenge{GuildID: place.guild, ChannelID: place.channel, From: from, To: to, Tier: tier, CreatedAt: now, ExpiresAt: now.Add(ChallengeFor)}
	if err := b.store.CreateChallenge(ctx, c); err != nil {
		if errors.Is(err, errChallengeBusy) {
			b.editReplyComps(i, "**"+escapeName(toName)+"** already has a challenge waiting. Try again in a few minutes.", nil)
			return
		}
		log.Printf("challenge save: %v", err)
		b.editReplyComps(i, "Couldn't save that. Try again.", promptButtons(i))
		return
	}
	msg, err := b.postMessage(place.channel, &discordgo.MessageSend{
		Content:         ChallengePostText(b.displayName(place.guild, from), to, tier, c.ExpiresAt) + b.jaLine(jaPostLines.challenge, to),
		Components:      ChallengeButtons(c.ID),
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{to}}})
	if err != nil {
		log.Printf("challenge post in %s: %v", place.guild, err)
		_ = b.store.DeleteChallenge(ctx, c.ID)
		b.editReplyComps(i, "The bot couldn't post the challenge. Try again in a minute.", nil)
		return
	}
	if err := b.store.SetChallengePost(ctx, c.ID, place.channel, msg.ID); err != nil {
		log.Printf("challenge post id: %v", err)
	}
	b.editReplyComps(i, iconPrefix("ui_check")+fmt.Sprintf("Challenge sent to **%s** in <#%s>. If they accept, you get one ping there. It ends %s.",
		escapeName(toName), place.channel, ts(c.ExpiresAt, "R")), nil)
}

// challengeTick: open challenges that ran out are marked so and their posts say so (no pings).
func (b *Bot) challengeTick(ctx context.Context) {
	if b.store == nil {
		return
	}
	cs, err := b.store.ExpireChallenges(ctx, b.now())
	if err != nil {
		log.Printf("challenges expire: %v", err)
		return
	}
	for _, c := range cs {
		b.editChallengePost(c, "expired", nil)
	}
}

// editChallengePost shows c's end on its post (no pings); comps nil = no buttons.
func (b *Bot) editChallengePost(c Challenge, state string, comps []discordgo.MessageComponent) {
	if c.ChannelID == "" || c.MessageID == "" {
		return
	}
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	text := ChallengeEndText(state, b.displayName(c.GuildID, c.From), b.displayName(c.GuildID, c.To), c.Tier)
	if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: c.MessageID, Channel: c.ChannelID, Content: &text,
		Components: &comps, AllowedMentions: noMentions()}); err != nil {
		log.Printf("challenge %d post: %v", c.ID, err)
	}
}

// onChallengeAnswer: Accept / Not now on the post. Only the challenged player; the first answer wins.
func (b *Bot) onChallengeAnswer(i *discordgo.InteractionCreate, idText string, accept bool) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	c, ok, err := b.store.ChallengeByID(ctx, id)
	if err != nil {
		b.replyEphemeral(i, "Couldn't read that. Try again.")
		return
	}
	if !ok {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	user := i.Member.User.ID
	if user != c.To {
		b.replyEphemeral(i, "Only **"+escapeName(b.displayName(c.GuildID, c.To))+"** can answer this challenge.")
		return
	}
	now := b.now()
	if c.State != ChallengeStateOpen {
		b.replyEphemeral(i, "This challenge is already answered or ran out.")
		return
	}
	if !now.Before(c.ExpiresAt) {
		b.challengeTick(ctx)
		b.replyEphemeral(i, "This challenge ran out.")
		return
	}
	if !accept {
		if ok, err := b.store.AnswerChallenge(ctx, id, "declined", now); err != nil || !ok {
			b.replyEphemeral(i, "This challenge is already answered or ran out.")
			return
		}
		b.editChallengePost(c, "declined", nil)
		b.replyEphemeral(i, "Okay. **"+escapeName(b.displayName(c.GuildID, c.From))+"** isn't pinged.")
		return
	}
	b.defer_(i, true)
	banned := b.bannedSet(ctx)
	if banned[c.To] {
		b.editReply(i, "You can't battle while your game is banned.")
		return
	}
	mine, err := b.api.Profiles(ctx, c.To)
	theirs, err2 := b.api.Profiles(ctx, c.From)
	if err != nil || err2 != nil {
		b.editReply(i, "The game server didn't answer. Select **Accept** again in a minute.")
		return
	}
	theirs = profilesOf(theirs, c.From)
	if len(theirs) == 0 || banned[c.From] {
		b.editReply(i, "**"+escapeName(b.displayName(c.GuildID, c.From))+"** can't battle right now (no linked game). Nothing was sent.")
		return
	}
	if ok, err := b.store.AnswerChallenge(ctx, id, "accepted", now); err != nil || !ok {
		b.editReply(i, "This challenge is already answered or ran out.")
		return
	}
	b.editChallengePost(c, "accepted", FriendCodesButton(c.ID))
	fromName, toName := b.displayName(c.GuildID, c.From), b.displayName(c.GuildID, c.To)
	b.editReply(i, FriendCodesText(fromName, theirs, profilesOf(mine, c.To)))
	if _, err := b.postMessage(c.ChannelID, &discordgo.MessageSend{
		Content:         fmt.Sprintf("%s **%s** accepted your challenge.", mention(c.From), escapeName(toName)) + b.jaLine(jaPostLines.accepted, c.From),
		Components:      FriendCodesButton(c.ID),
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{c.From}},
		Reference:       &discordgo.MessageReference{MessageID: c.MessageID, ChannelID: c.ChannelID, GuildID: c.GuildID, FailIfNotExists: boolPtr(false)}}); err != nil {
		log.Printf("challenge %d accepted ping: %v", c.ID, err)
	}
}

// onChallengeCodes: [Friend codes] on an accepted challenge: either player's own private view.
func (b *Bot) onChallengeCodes(i *discordgo.InteractionCreate, idText string) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	c, ok, err := b.store.ChallengeByID(ctx, id)
	if err != nil || !ok || c.State != "accepted" {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	user := i.Member.User.ID
	if user != c.From && user != c.To {
		b.replyEphemeral(i, fmt.Sprintf("Only **%s** and **%s** can see these friend codes.",
			escapeName(b.displayName(c.GuildID, c.From)), escapeName(b.displayName(c.GuildID, c.To))))
		return
	}
	other := c.From
	if user == c.From {
		other = c.To
	}
	b.defer_(i, true)
	mine, err := b.api.Profiles(ctx, user)
	theirs, err2 := b.api.Profiles(ctx, other)
	if err != nil || err2 != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	b.editReply(i, FriendCodesText(b.displayName(c.GuildID, other), profilesOf(theirs, other), profilesOf(mine, user)))
}

// dropChallengePosts (/forget-me): the player's challenge posts are deleted before their rows go.
func (b *Bot) dropChallengePosts(ctx context.Context, user string) {
	if b.store == nil {
		return
	}
	cs, err := b.store.ChallengesOf(ctx, user)
	if err != nil {
		log.Printf("forget %s: challenges: %v", user, err)
		return
	}
	for _, c := range cs {
		if c.ChannelID != "" && c.MessageID != "" {
			_ = b.s.ChannelMessageDelete(c.ChannelID, c.MessageID)
		}
	}
}

// onChallengeMenu: the member Apps menu "Challenge to a battle".
func (b *Bot) onChallengeMenu(i *discordgo.InteractionCreate, g *GuildConfig, target string) {
	d := i.ApplicationCommandData()
	if d.Resolved != nil && d.Resolved.Users[target] != nil && d.Resolved.Users[target].Bot {
		b.replyEphemeral(i, "Bots don't battle. Pick a player.")
		return
	}
	b.onChallengeOpen(i, g, target, nil)
}

// onB60Component routes the x60: components.
func (b *Bot) onB60Component(i *discordgo.InteractionCreate, g *GuildConfig, id string) {
	rest := strings.TrimPrefix(id, b60Prefix)
	kind, args, _ := strings.Cut(rest, ":")
	parts := strings.Split(args, ":")
	user := i.Member.User.ID
	switch kind {
	case "st": // P9: x60:st:<player>:<minutes>
		b.onLFBStay(i, args)
	case "cp": // P46: [Challenge someone]: the member pick, privately
		b.deferPrivate(i)
		ctx, cancel := b.ctx()
		defer cancel()
		b.editReplyComps(i, "Who do you want to challenge? Pick a player who is on the Looking for a battle board or has battle pings on.",
			append(b.lookingSelect(ctx, g, user), ChallengePickRow(user)...))
	case "cu": // the member pick: x60:cu:<player>
		if len(parts) != 1 || parts[0] != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
		vals := i.MessageComponentData().Values
		if len(vals) != 1 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.onChallengeOpen(i, g, vals[0], ChallengePickRow(user))
	case "cb": // the board's select (anyone)
		vals := i.MessageComponentData().Values
		if len(vals) != 1 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.onChallengeOpen(i, g, vals[0], nil)
	case "pc": // [Challenge Tyra] on a /profile reply: x60:pc:<target>
		if len(parts) != 1 {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		b.onChallengeOpen(i, g, parts[0], nil)
	case "ct": // the tier select on the card: x60:ct:<from>:<to>
		if len(parts) != 2 || !digitsOnly(parts[0]) || !digitsOnly(parts[1]) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		if parts[0] != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
		vals := i.MessageComponentData().Values
		tier := ""
		if len(vals) == 1 && vals[0] != challengeAnyTier {
			tier = vals[0]
		}
		if len(vals) != 1 || !validChallengeTier(tier) {
			b.replyEphemeral(i, StaleButtonText)
			return
		}
		ctx, cancel := b.ctx()
		defer cancel()
		text, comps := b.challengeCard(ctx, parts[0], parts[1], b.displayName(g.GuildID, parts[1]), tier)
		_ = b.respondPrivate(i, &discordgo.InteractionResponseData{Content: text, Components: comps})
	case "cs":
		b.onChallengeSend(i, g, parts)
	case "cx": // Don't send
		if len(parts) != 1 || parts[0] != user {
			b.replyEphemeral(i, NotYourButtonText)
			return
		}
		_ = b.respondPrivate(i, &discordgo.InteractionResponseData{Content: "Not sent.", Components: []discordgo.MessageComponent{}})
	case "ca", "cn":
		b.onChallengeAnswer(i, args, kind == "ca")
	case "cf":
		b.onChallengeCodes(i, args)
	default:
		b.replyEphemeral(i, StaleButtonText)
	}
}
