package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Batch 125 (bot overhaul step 6, owner 2026-12-21): Ranked or Casual. Each player picks one with a button on the settings
// card (Casual until they do). A match counts for ratings only if both were Ranked when it started. Any other match is
// casual: not posted, no score asked, no rating or match XP; the players see it in their match list with what the game server saw
// (serverresults.go). A set of a running tournament is never casual. Off until "rating_modes" is true in ffcbot.json;
// while it is off, every match counts as before.

type Batch125 struct {
	RatingModes bool `json:"rating_modes,omitempty"`
}

// schema125: every choice with its time, so a match goes by the choice at its start, whatever was pressed since.
const schema125 = `
CREATE TABLE IF NOT EXISTS member_modes (
	discord_id text NOT NULL,
	at timestamptz NOT NULL,
	ranked boolean NOT NULL,
	PRIMARY KEY (discord_id, at)
);
`

const (
	SkipCasual     = "casual" // matches.skip_reason of a casual match
	RankedRoleName = "Ranked"
	CasualRoleName = "Casual"
)

// SetMode records player id's choice from at on.
func (s *Store) SetMode(ctx context.Context, id string, ranked bool, at time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO member_modes (discord_id, at, ranked) VALUES ($1, $2, $3)
		ON CONFLICT (discord_id, at) DO UPDATE SET ranked = EXCLUDED.ranked`, id, at, ranked)
	return err
}

// RankedAt: whether player id was Ranked at t (false = Casual, also when they never chose).
func (s *Store) RankedAt(ctx context.Context, id string, t time.Time) (bool, error) {
	var r bool
	err := s.pool.QueryRow(ctx, `SELECT ranked FROM member_modes WHERE discord_id = $1 AND at <= $2 ORDER BY at DESC LIMIT 1`, id, t).Scan(&r)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return r, err
}

func init() {
	// /forget-me deletes the choices; a transfer moves them (the new account's own ones win).
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO member_modes (discord_id, at, ranked) SELECT $2, at, ranked FROM member_modes
				WHERE discord_id = $1 AND NOT EXISTS (SELECT 1 FROM member_modes WHERE discord_id = $2)`, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM member_modes WHERE discord_id = $1`, from)
		return err
	})
}

// isCasual: m is a casual match (see the top of this file). An error means it can't be told yet: the caller tries again.
func (b *Bot) isCasual(ctx context.Context, m *Match) (bool, error) {
	if !b.cfg().RatingModes {
		return false, nil
	}
	for _, id := range []string{m.A, m.B} {
		ranked, err := b.store.RankedAt(ctx, id, m.StartedAt)
		if err != nil {
			return false, err
		}
		if ranked {
			continue
		}
		set, err := b.inTournamentSet(ctx, m)
		return !set, err
	}
	return false, nil
}

// EnterCasualText: why a mod can't add a match (batch 144): added by hand it would be rated, against both players' choice.
const EnterCasualText = "That match was casual, so it can't be added: at that time they weren't both **Ranked** (`/settings`), and they had no open tournament set."

// enterCasual: why a match of a and bID at t can't be added by hand, "" when it can.
func (b *Bot) enterCasual(ctx context.Context, a, bID string, at time.Time) string {
	casual, err := b.isCasual(ctx, &Match{A: a, B: bID, StartedAt: at})
	switch {
	case err != nil:
		log.Printf("enter match: ranked or casual: %v", err)
		return "Couldn't check whether they were Ranked. Try again."
	case casual:
		return EnterCasualText
	}
	return ""
}

// inTournamentSet: m's players have an open set in a running tournament (looks only; postMatch attaches it).
func (b *Bot) inTournamentSet(ctx context.Context, m *Match) (bool, error) {
	ts, err := b.store.RunningTournaments(ctx)
	if err != nil {
		return false, err
	}
	for _, t := range ts {
		ms, err := b.store.TMatches(ctx, t.ID)
		if err != nil {
			return false, err
		}
		if FindSetForPair(ms, m.A, m.B, m.StartedAt) != nil {
			return true, nil
		}
	}
	return false, nil
}

// CasualLine: a casual match in who's match list: what the game server saw, from who's side.
func CasualLine(m *Match, who string) string {
	s, ok := ParseServerSaw(m.ServerSaw)
	if !ok {
		return "casual"
	}
	if m.A != who {
		s.A, s.B = s.B, s.A
	}
	line := "casual"
	if s.Total() > 0 {
		line += fmt.Sprintf(" · battles %d–%d", s.A, s.B)
		if s.D > 0 {
			line += ", " + plural(s.D, "draw", "draws")
		}
	}
	if n := s.Unclear; n > 0 {
		line += fmt.Sprintf(" · %d without a sure winner", n)
	}
	return line
}

// CasualRecord: player id's battles in casual matches as the game server saw them; only sure results.
func (s *Store) CasualRecord(ctx context.Context, id string) (Score, error) {
	var r Score
	err := s.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE (m.a_discord = $1) = (g.winner = 'a') AND g.winner IN ('a', 'b')),
		count(*) FILTER (WHERE (m.a_discord = $1) <> (g.winner = 'a') AND g.winner IN ('a', 'b')), count(*) FILTER (WHERE g.winner = 'd')
		FROM server_games g JOIN matches m ON m.id = g.match_id
		WHERE m.skip_reason = $2 AND (m.a_discord = $1 OR m.b_discord = $1)`, id, SkipCasual).Scan(&r.A, &r.B, &r.D)
	return r, err
}

// CasualRecordLine for the profile ("" = no casual battle with a sure result).
func CasualRecordLine(r Score) string {
	if r.Total() == 0 {
		return ""
	}
	line := fmt.Sprintf("Casual battles: %d won, %d lost", r.A, r.B)
	if r.D > 0 {
		line += ", " + plural(r.D, "draw", "draws")
	}
	return line
}

// ModeLine and modeButton: the player's choice on the settings card.
func ModeLine(ranked bool) string {
	if ranked {
		return "Matches: **Ranked** (rated when your opponent is Ranked too)"
	}
	return "Matches: **Casual** (not rated and not posted, except tournament sets)"
}

func modeButton(ranked bool, user string) discordgo.MessageComponent {
	if ranked {
		return discordgo.Button{Label: "Switch to Casual", Style: discordgo.SecondaryButton, CustomID: settingsID("casual", user)}
	}
	return discordgo.Button{Label: "Switch to Ranked", Style: discordgo.SuccessButton, CustomID: settingsID("ranked", user)}
}

// rankedOrCasualButton opens the presser's own ModeCard, privately.
func rankedOrCasualButton() discordgo.MessageComponent {
	return discordgo.Button{Label: "Ranked or Casual", Style: discordgo.PrimaryButton, CustomID: uxPrefix + "p:mode"}
}

// ModeCard: the private answer to **Ranked or Casual** on the Get started panel (batch 198); head "" = what they are now. Its button
// has its own id, so the answer is this card again and not the settings card.
func ModeCard(ranked bool, head string) (string, []discordgo.MessageComponent) {
	now, btn := CasualRoleName, discordgo.Button{Label: "Switch to Ranked", Style: discordgo.SuccessButton, CustomID: uxPrefix + "p:mode:ranked"}
	if ranked {
		now, btn = RankedRoleName, discordgo.Button{Label: "Switch to Casual", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "p:mode:casual"}
	}
	if head == "" {
		head = "**You're " + now + " now.**"
	}
	text := head + "\n" +
		"• **Ranked**: when your opponent is Ranked too, the match is posted and changes your rating.\n" +
		"• **Casual**: no posts, no rating. See them in **My matches**. Tournament sets are posted anyway.\n" +
		"Your choice shows as a role on your Discord profile and on `/profile`. Change it any time."
	return text, buttonRow(btn)
}

// showModeCard answers the panel's Ranked or Casual button.
func (b *Bot) showModeCard(i *discordgo.InteractionCreate) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	user := i.Member.User.ID
	if !b.cfg().RatingModes || b.store == nil {
		b.editReplyComps(i, StaleButtonText, nil)
		return
	}
	ranked, err := b.store.RankedAt(ctx, user, b.now())
	if err != nil {
		log.Printf("mode of %s: %v", user, err)
		b.editReplyComps(i, "Couldn't read your settings. Try again.", nil)
		return
	}
	text, comps := ModeCard(ranked, "")
	b.editReplyComps(i, text, comps)
}

// pickMode: the button of ModeCard.
func (b *Bot) pickMode(i *discordgo.InteractionCreate, ranked bool) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	if !b.cfg().RatingModes || b.store == nil {
		b.editReplyComps(i, StaleButtonText, nil)
		return
	}
	saved, note := b.setMode(ctx, i.Member, ranked)
	if !saved {
		b.editReplyComps(i, note, promptButtons(i))
		return
	}
	now := CasualRoleName
	if ranked {
		now = RankedRoleName
	}
	noGame := b.noGame(ctx, i.Member.User.ID)
	head := "**Saved. You're " + now + " from your next match.**" + note
	if noGame {
		head += " " + linkNowText
	}
	text, comps := ModeCard(ranked, head)
	if noGame {
		comps = append(linkFirstButtons(), comps...)
	}
	b.editReplyComps(i, text, comps)
}

// linkNowText: after a choice of a player without a game, whose matches can't count yet.
const linkNowText = "Now link your game."

// noGame: user surely has no linked game (false when the game server doesn't answer).
func (b *Bot) noGame(ctx context.Context, user string) bool {
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		log.Printf("games of %s: %v", user, err)
	}
	return err == nil && len(ps) == 0
}

// setMode saves the choice and gives its role. saved = false: note says why not; else note is "" or a sentence about the role.
func (b *Bot) setMode(ctx context.Context, member *discordgo.Member, ranked bool) (saved bool, note string) {
	if !b.cfg().RatingModes {
		return false, StaleButtonText
	}
	if err := b.store.SetMode(ctx, member.User.ID, ranked, b.now()); err != nil {
		log.Printf("mode %s: %v", member.User.ID, err)
		return false, "Couldn't save that. Try again."
	}
	if !b.setModeRoles(ctx, member.User.ID, ranked) {
		note = " Your role didn't change, but your choice counts."
	}
	return true, note
}

// setModeRoles: user has the role of their choice, Ranked or Casual, and not the other one, in every server of the bot they are in
// (batch 126; batch 198: Casual too, so everybody's Discord profile shows one). The role only shows the choice; the saved one
// decides. false = one couldn't be changed.
func (b *Bot) setModeRoles(ctx context.Context, user string, ranked bool) bool {
	given := b.setModeRole(ctx, user, ranked, true)
	return b.setModeRole(ctx, user, !ranked, false) && given
}

// dropModeRoles takes both roles away (nothing linked any more, Delete my data, a moved account).
func (b *Bot) dropModeRoles(ctx context.Context, user string) {
	b.setModeRole(ctx, user, true, false)
	b.setModeRole(ctx, user, false, false)
}

// giveModeRoles: user linked a game, or has the choice of a moved account.
func (b *Bot) giveModeRoles(ctx context.Context, user string) {
	if !b.cfg().RatingModes || b.store == nil {
		return
	}
	ranked, err := b.store.RankedAt(ctx, user, b.now())
	if err != nil {
		log.Printf("mode of %s: %v", user, err)
		return
	}
	b.setModeRoles(ctx, user, ranked)
}

// setModeRole gives or takes user's Ranked (or Casual) role in every server.
func (b *Bot) setModeRole(ctx context.Context, user string, ranked, on bool) bool {
	if b.store == nil {
		return true
	}
	ok := true
	for _, g := range b.guildList() {
		if on && !b.isMember(g.GuildID, user) {
			continue
		}
		id, err := b.modeRole(ctx, g.GuildID, ranked, on)
		if err == nil && id != "" && (on || b.isMember(g.GuildID, user)) {
			if on {
				err = b.s.GuildMemberRoleAdd(g.GuildID, user, id)
			} else {
				err = b.s.GuildMemberRoleRemove(g.GuildID, user, id)
			}
		}
		if err != nil {
			log.Printf("ranked/casual role %s %s: %v", g.GuildID, user, err)
			ok = false
		}
	}
	return ok
}

// syncModeRoles: every linked player has the role of their choice (batch 198): those who were linked before the Casual role existed,
// and those who joined a server later. Runs with the full sync of the linked role, paced as that one.
func (b *Bot) syncModeRoles() {
	if !b.cfg().RatingModes || b.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids, err := b.linkedPlayers(ctx)
	if err != nil {
		return
	}
	for _, user := range ids {
		for _, g := range b.guildList() {
			mem, err := b.s.GuildMember(g.GuildID, user)
			if err == nil && mem != nil {
				b.fixModeRoles(ctx, g.GuildID, user, mem.Roles)
			}
			if !b.noPace {
				time.Sleep(linkedPace)
			}
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// fixModeRoles: user, who has roles in server gid, gets the one of their choice and loses the other.
func (b *Bot) fixModeRoles(ctx context.Context, gid, user string, roles []string) {
	ranked, err := b.store.RankedAt(ctx, user, b.now()) // read now: a button may have been pressed since the sync began
	if err != nil {
		log.Printf("mode of %s: %v", user, err)
		return
	}
	id, err := b.modeRole(ctx, gid, ranked, true)
	if err == nil && !slices.Contains(roles, id) {
		err = b.s.GuildMemberRoleAdd(gid, user, id)
	}
	if err == nil {
		if id, err = b.modeRole(ctx, gid, !ranked, false); err == nil && id != "" && slices.Contains(roles, id) {
			err = b.s.GuildMemberRoleRemove(gid, user, id)
		}
	}
	if err != nil {
		log.Printf("ranked/casual role %s %s: %v", gid, user, err)
	}
}

// modeRoleOf: the saved-id key and the name of the Ranked or the Casual role.
func modeRoleOf(ranked bool) (key, name string) {
	if ranked {
		return rankedRoleKey, RankedRoleName
	}
	return casualRoleKey, CasualRoleName
}

// modeRole: server gid's Ranked or Casual role ("" = none; made when create is set).
func (b *Bot) modeRole(ctx context.Context, gid string, ranked, create bool) (string, error) {
	prefix, name := modeRoleOf(ranked)
	return b.ownRole(ctx, gid, prefix, name, create)
}

// ownRole: a role of the bot in server gid, by its saved id ("" = none; made when create is set). A server may rename and colour it.
func (b *Bot) ownRole(ctx context.Context, gid, prefix, name string, create bool) (string, error) {
	b.b17.roleMu.Lock() // batch 148: two first presses at once made two roles
	defer b.b17.roleMu.Unlock()
	key := prefix + gid
	id, err := b.store.Meta(ctx, key)
	if err != nil {
		return "", err
	}
	if id != "" {
		roles, err := b.s.GuildRoles(gid)
		if err != nil {
			return id, nil // can't check now: keep using it
		}
		for _, r := range roles {
			if r.ID == id {
				return id, nil
			}
		}
	}
	if !create {
		return "", nil // none, or deleted by hand
	}
	no, none := false, int64(0)
	r, err := b.s.GuildRoleCreate(gid, &discordgo.RoleParams{Name: name, Hoist: &no, Mentionable: &no, Permissions: &none})
	if err != nil {
		b.modLogOnce(ctx, gid, prefix, fmt.Sprintf("Couldn't create the \"%s\" role (%s). Give the bot **Manage Roles**.", name, discordReason(err)))
		return "", err
	}
	if err := b.store.SetMeta(ctx, key, r.ID); err != nil {
		// A role the bot doesn't remember would stay on its player for good, and the next press would make another one.
		if derr := b.s.GuildRoleDelete(gid, r.ID); derr != nil {
			log.Printf("role %s in %s: not saved and not deleted: %v", r.ID, gid, derr)
		}
		return "", err
	}
	return r.ID, nil
}

const (
	rankedRoleKey  = "ranked_role:"
	casualRoleKey  = "casual_role:"
	modesShownKey  = "modes_shown" // "1" while the panels and roles are those of the modes being on
	modesTickEvery = 10 * time.Minute
)

// modesTick brings the panels and the Ranked roles in line after rating_modes was switched (a config change is read on
// SIGHUP; this follows within modesTickEvery). On: every player who is Ranked gets the role. Off: the bot deletes its
// Ranked and Casual roles; the choices stay saved. A step that fails is tried again on the next tick.
func (b *Bot) modesTick() {
	if b.store == nil || b.s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	was, err := b.store.Meta(ctx, modesShownKey)
	on := b.cfg().RatingModes
	want := map[bool]string{true: "1"}[on]
	if err != nil || was == want && (on || !b.hasModeRole(ctx)) {
		return
	}
	done := true
	if on {
		ids, err := b.store.RankedPlayers(ctx)
		if err != nil {
			log.Printf("modes: %v", err)
			return
		}
		for _, id := range ids {
			done = b.setModeRoles(ctx, id, true) && done
		}
	} else {
		for _, g := range b.guildList() {
			for _, ranked := range []bool{true, false} {
				key, name := modeRoleOf(ranked)
				id, err := b.modeRole(ctx, g.GuildID, ranked, false)
				if err == nil && id != "" {
					err = b.s.GuildRoleDelete(g.GuildID, id)
				}
				if err == nil {
					err = b.store.SetMeta(ctx, key+g.GuildID, "")
				}
				if err != nil {
					log.Printf("modes: %s role in %s: %v", name, g.GuildID, err)
					done = false
				}
			}
		}
	}
	b.refreshPanels(ctx, b.panelStatusLine())
	if !done {
		return
	}
	if err := b.store.SetMeta(ctx, modesShownKey, want); err != nil {
		log.Printf("modes: %v", err)
		return
	}
	log.Printf("Ranked or Casual is now %s", map[bool]string{true: "on", false: "off"}[on])
}

// hasModeRole: the bot still has a Ranked or Casual role in a server. A player's own choice makes one before the first complete round
// is noted in modesShownKey, so "off" can't go by that alone (batch 148).
func (b *Bot) hasModeRole(ctx context.Context) bool {
	for _, g := range b.guildList() {
		for _, key := range []string{rankedRoleKey, casualRoleKey} {
			if id, err := b.store.Meta(ctx, key+g.GuildID); err == nil && id != "" {
				return true
			}
		}
	}
	return false
}

// RankedPlayers: everybody whose last choice is Ranked.
func (s *Store) RankedPlayers(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id FROM (SELECT DISTINCT ON (discord_id) discord_id, ranked FROM member_modes
		ORDER BY discord_id, at DESC) l WHERE ranked ORDER BY discord_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// modeTexts: what the help texts, the link answer and the panel say while the modes are on (old, new). Each old text is
// checked by a test, so a reworded help text can't lose its other half.
var modeTexts = []string{
	"• Only **2+ minute** battles between **linked** players count.",
	"• Everybody starts as **Casual**: no post, no rating (tournament sets are always posted).\n" +
		"• Rated matches: both of you **linked** and **Ranked** (`/settings`) when the match starts, **2+ minutes**.",
	"• One rating per Discord account, from **1000**.",
	"• Only matches where both players are **Ranked** (`/settings`) are rated. One rating per Discord account, from **1000**.",
	"(or `/settings`): leaderboards, home server,",
	"(or `/settings`): Ranked or Casual, leaderboards, home server,",
	"Next: find a battle or challenge someone. The score shows by itself.",
	casualNowText + " Then find a battle or challenge someone.",
	"3. Battle a linked player online\n4. The bot posts the score by itself",
	"3. Battle a linked player online. You start as **Casual**: no post, no rating\n" +
		"4. Want rated matches? Both of you switch to **Ranked** in `/settings`. Then the bot posts every match with its score by itself",
	"3. Battle a linked player. The score shows by itself",
	"3. Battle a linked player. You start as **Casual**: no post, no rating\n" +
		"4. Want rated matches? Both of you select **Ranked or Casual** and switch to **Ranked**. Then the bot posts every match with its score by itself",
}

// casualNowText, rankedNowText: a player's choice after linking a game. A player can link more than one, so this says what
// they are now, not that they are new (batch 127).
const (
	casualNowText = "You're **Casual** now. Want rated matches? Select **Ranked or Casual**."
	rankedNowText = "You're **Ranked**: matches against other Ranked players are rated."
)

// isRanked: user's choice now; false while the modes are off or when it can't be read.
func (b *Bot) isRanked(ctx context.Context, user string) bool {
	if !b.cfg().RatingModes || b.store == nil {
		return false
	}
	ranked, err := b.store.RankedAt(ctx, user, b.now())
	if err != nil {
		log.Printf("mode of %s: %v", user, err)
	}
	return ranked
}

// linkedText: the private "linked" answer for user, with their choice while the modes are on.
func (b *Bot) linkedText(ctx context.Context, user, name string) string {
	if b.isRanked(ctx, user) {
		return LinkedText(name) + "\n" + rankedNowText
	}
	return b.modesText(LinkedText(name))
}

// modesText is text as players should see it: changed by modeTexts while the modes are on.
func (b *Bot) modesText(text string) string {
	if !b.cfg().RatingModes {
		return text
	}
	return strings.NewReplacer(modeTexts...).Replace(text)
}

// FeatureList is the pinned feature list; with the modes on, its first Playing line says what is posted.
func FeatureList(modes bool) string {
	if !modes {
		return FeatureListText
	}
	return strings.Replace(FeatureListText, featureListPlaying,
		"• **Ranked or Casual**: everybody starts as Casual, with no posts and no rating. Pick Ranked in `/settings`: when both players are Ranked, the match is posted and rated.\n"+
			"• The game server decides the score by itself. Something wrong? Select **Contest** on the post.\n", 1)
}

const featureListPlaying = "• Battles between linked players post by themselves, with the score from the game server. Something wrong? Select **Contest** on the post.\n"
