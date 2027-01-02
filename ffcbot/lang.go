package main

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/jackc/pgx/v5"
)

// Japanese (batch 202). The bot writes everything in English; an answer that only a player who reads Japanese sees is put into Japanese
// on its way to Discord (say, sayForm), from the one table in ja.go. Posts others see stay English, some with a short Japanese line
// under them (jaLine).
//
// Who reads Japanese: a player whose Discord is Japanese, or who pressed **日本語** on the Get started panel; **English** takes that
// back. member_lang keeps the choice, and that a player's Discord is Japanese (chosen = false: a match post has nobody's language
// with it). It goes with Delete my data and moves with a moved account. Only the button gives the role.
//
// Off for everybody: "japanese_off": true in ffcbot.json (read on SIGHUP).

type Batch202 struct {
	JapaneseOff bool `json:"japanese_off,omitempty"`
}

const schema202 = `
CREATE TABLE IF NOT EXISTS member_lang (discord_id text PRIMARY KEY, lang text NOT NULL, chosen boolean NOT NULL);
`

const (
	langJA     = "ja"
	langEN     = "en"
	jaRoleKey  = "ja_role:" // + guild id, as the Ranked and Casual roles
	jaRoleName = "日本語"
)

type memberLang struct {
	Lang   string
	Chosen bool
}

func init() {
	memberRewriteHooks = append(memberRewriteHooks, func(ctx context.Context, tx pgx.Tx, from, to string, forget bool) error {
		if !forget {
			if _, err := tx.Exec(ctx, `INSERT INTO member_lang (discord_id, lang, chosen) SELECT $2, lang, chosen FROM member_lang WHERE discord_id = $1
				ON CONFLICT (discord_id) DO UPDATE SET lang = EXCLUDED.lang, chosen = EXCLUDED.chosen WHERE EXCLUDED.chosen AND NOT member_lang.chosen`, from, to); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM member_lang WHERE discord_id = $1`, from)
		return err
	})
}

// ---------------------------------------------------------------- store

// SetMemberLang saves l for player id (an empty Lang: nothing is kept).
func (s *Store) SetMemberLang(ctx context.Context, id string, l memberLang) error {
	if l.Lang == "" {
		_, err := s.pool.Exec(ctx, `DELETE FROM member_lang WHERE discord_id = $1`, id)
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO member_lang (discord_id, lang, chosen) VALUES ($1, $2, $3)
		ON CONFLICT (discord_id) DO UPDATE SET lang = EXCLUDED.lang, chosen = EXCLUDED.chosen`, id, l.Lang, l.Chosen)
	return err
}

func (s *Store) MemberLangs(ctx context.Context) (map[string]memberLang, error) {
	rows, err := s.pool.Query(ctx, `SELECT discord_id, lang, chosen FROM member_lang`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]memberLang{}
	for rows.Next() {
		var id string
		var l memberLang
		if err := rows.Scan(&id, &l.Lang, &l.Chosen); err != nil {
			return nil, err
		}
		out[id] = l
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- who reads what

// langState: member_lang in memory (nil = read it at the next use), and the answers that others can see too.
type langState struct {
	mu     sync.Mutex
	all    map[string]memberLang
	public map[string]bool // interaction ids, while they are handled
}

// memberLangOf: what is kept for user. Without the table (a database that doesn't answer) only the player's Discord counts.
func (b *Bot) memberLangOf(user string) memberLang {
	l := &b.langs
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.all == nil {
		if b.store == nil {
			return memberLang{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond) // an answer waits for this
		defer cancel()
		all, err := b.store.MemberLangs(ctx)
		if err != nil {
			log.Printf("languages: %v", err)
			return memberLang{}
		}
		l.all = all
	}
	return l.all[user]
}

// saveLang keeps v for user.
func (b *Bot) saveLang(ctx context.Context, user string, v memberLang) error {
	if b.store == nil {
		return errors.New("no database")
	}
	if err := b.store.SetMemberLang(ctx, user, v); err != nil {
		return err
	}
	b.langs.mu.Lock()
	defer b.langs.mu.Unlock()
	if b.langs.all != nil {
		b.langs.all[user] = v
	}
	return nil
}

// reloadLangs: the table was changed elsewhere (Delete my data, a moved account).
func (b *Bot) reloadLangs() {
	b.langs.mu.Lock()
	defer b.langs.mu.Unlock()
	b.langs.all = nil
}

// inJapanese: the presser reads Japanese.
func (b *Bot) inJapanese(i *discordgo.InteractionCreate) bool {
	if b.cfg().JapaneseOff || i.Member == nil || i.Member.User == nil {
		return false
	}
	if l := b.memberLangOf(i.Member.User.ID); l.Chosen {
		return l.Lang == langJA
	}
	return i.Locale == discordgo.Japanese
}

// noteLang remembers that the presser's Discord is Japanese (and forgets it when it isn't any more).
func (b *Bot) noteLang(i *discordgo.InteractionCreate) {
	if b.cfg().JapaneseOff || b.store == nil || i.Locale == "" {
		return
	}
	if i.Type == discordgo.InteractionMessageComponent && strings.HasPrefix(i.MessageComponentData().CustomID, "forget:") {
		return // Delete my data: this press must not save it again
	}
	user := i.Member.User.ID
	is := b.memberLangOf(user)
	want := memberLang{}
	if i.Locale == discordgo.Japanese {
		want.Lang = langJA
	}
	if is.Chosen || is == want {
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	if err := b.saveLang(ctx, user, want); err != nil {
		log.Printf("language of %s: %v", user, err)
	}
}

// jaLine: a short Japanese line for the end of a post others see too, when one of its players reads Japanese ("" otherwise).
func (b *Bot) jaLine(line string, players ...string) string {
	if b.cfg().JapaneseOff || !slices.ContainsFunc(players, func(id string) bool { return b.memberLangOf(id).Lang == langJA }) {
		return ""
	}
	return "\n-# " + line
}

// ---------------------------------------------------------------- on the way to Discord

// markPublic: the answer to i is for everybody (public) or for the presser only.
func (b *Bot) markPublic(i *discordgo.InteractionCreate, public bool) {
	b.langs.mu.Lock()
	defer b.langs.mu.Unlock()
	if !public {
		delete(b.langs.public, i.ID)
		return
	}
	if b.langs.public == nil {
		b.langs.public = map[string]bool{}
	}
	b.langs.public[i.ID] = true
}

func (b *Bot) isPublic(i *discordgo.InteractionCreate) bool {
	b.langs.mu.Lock()
	defer b.langs.mu.Unlock()
	return b.langs.public[i.ID]
}

// say: an answer only the presser of i sees, in their language.
func (b *Bot) say(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) (string, []discordgo.MessageComponent) {
	if !b.inJapanese(i) {
		return text, comps
	}
	return jaMessage(text, comps)
}

// sayEdit: the same for an edit of the answer to i, which others may see.
func (b *Bot) sayEdit(i *discordgo.InteractionCreate, text string, comps []discordgo.MessageComponent) (string, []discordgo.MessageComponent) {
	if b.isPublic(i) {
		return text, comps
	}
	return b.say(i, text, comps)
}

// sayData: a whole private answer or a form.
func (b *Bot) sayData(i *discordgo.InteractionCreate, d *discordgo.InteractionResponseData) *discordgo.InteractionResponseData {
	if d == nil || !b.inJapanese(i) {
		return d
	}
	return jaData(d)
}

// ---------------------------------------------------------------- the button and the role

// langButton: **日本語** on the panel, **English** on its Japanese copy.
func langButton(ja bool) discordgo.MessageComponent {
	if ja {
		return discordgo.Button{Label: jaRoleName, Style: discordgo.PrimaryButton, CustomID: uxPrefix + "lang:" + langJA}
	}
	return discordgo.Button{Label: "English", Style: discordgo.SecondaryButton, CustomID: uxPrefix + "lang:" + langEN}
}

// panelJALine: the panel's one Japanese line. The panel itself is for everybody.
const panelJALine = "-# 日本語で読みたいときは、下の **日本語** を押してください。"

// What the button did, above the private copy of the panel.
const (
	langENText    = "**The bot answers you in English now.**"
	langENRole    = " The role " + jaRoleName + " is gone."
	langJAText    = "**ボットは、これからあなたに日本語で返事をします。**"
	langJARole    = "ロール「" + jaRoleName + "」も付きました。"
	langJARoleErr = "ロール「" + jaRoleName + "」は付けられませんでしたが、返事は日本語になります。"
)

// onLang: "ux:lang:<ja|en>": the choice, its role, and the panel in that language, privately.
func (b *Bot) onLang(i *discordgo.InteractionCreate, lang string) {
	if b.cfg().JapaneseOff || lang != langJA && lang != langEN {
		b.replyEphemeral(i, StaleButtonText)
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	user := i.Member.User.ID
	want := memberLang{Lang: lang, Chosen: true}
	if lang == langEN && i.Locale != discordgo.Japanese { // what they get without a choice
		want = memberLang{}
	}
	if err := b.saveLang(ctx, user, want); err != nil {
		log.Printf("language of %s: %v", user, err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	ok := b.setJARole(ctx, user, lang == langJA)
	d := b.panelCopy(lang == langJA)
	head := langENText
	switch {
	case lang == langJA && ok:
		head = langJAText + langJARole
	case lang == langJA:
		head = langJAText + langJARoleErr
	case ok:
		head += langENRole
	}
	d.Content = head + "\n\n" + d.Content
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &d.Content, Embeds: &d.Embeds, Components: &d.Components,
		AllowedMentions: noMentions()}); err != nil {
		log.Printf("language: %v", err)
	}
}

// panelCopy: the panel for one player, in Japanese or English, with the button for the other language.
func (b *Bot) panelCopy(ja bool) *discordgo.InteractionResponseData {
	m := b.panelIn(b.panelStatusLine(), langButton(!ja))
	// Not an embed: the next answer takes the card's place, and an embed would stay.
	d := &discordgo.InteractionResponseData{Content: "**" + m.Embeds[0].Title + "**\n" + m.Embeds[0].Description, Embeds: []*discordgo.MessageEmbed{}, Components: m.Components}
	if ja {
		d = jaData(d)
	}
	return d
}

// setJARole gives user the role in every server of the bot they are in, or takes it. false = one couldn't be changed.
func (b *Bot) setJARole(ctx context.Context, user string, on bool) bool {
	if b.store == nil {
		return false
	}
	ok := true
	for _, g := range b.guildList() {
		if !b.isMember(g.GuildID, user) {
			continue
		}
		id, err := b.ownRole(ctx, g.GuildID, jaRoleKey, jaRoleName, on)
		switch {
		case err != nil || id == "":
		case on:
			err = b.s.GuildMemberRoleAdd(g.GuildID, user, id)
		default:
			err = b.s.GuildMemberRoleRemove(g.GuildID, user, id)
		}
		if err != nil {
			log.Printf("japanese role %s %s: %v", g.GuildID, user, err)
			ok = false
		}
	}
	return ok
}

// giveJARole: user has the role if they chose Japanese (a moved account).
func (b *Bot) giveJARole(ctx context.Context, user string) {
	if l := b.memberLangOf(user); l.Chosen && l.Lang == langJA && !b.cfg().JapaneseOff {
		b.setJARole(ctx, user, true)
	}
}

// syncJARoles: who chose Japanese has the role, also in a server they joined later or got back to. With the full sync of the linked role.
func (b *Bot) syncJARoles() {
	if b.store == nil || b.cfg().JapaneseOff {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	all, err := b.store.MemberLangs(ctx)
	if err != nil {
		log.Printf("languages: %v", err)
		return
	}
	for user, l := range all {
		if !l.Chosen || l.Lang != langJA {
			continue
		}
		for _, g := range b.guildList() {
			mem, err := b.s.GuildMember(g.GuildID, user)
			if err == nil && mem != nil {
				id, err := b.ownRole(ctx, g.GuildID, jaRoleKey, jaRoleName, true)
				if err == nil && !slices.Contains(mem.Roles, id) && b.memberLangOf(user) == l { // still so
					err = b.s.GuildMemberRoleAdd(g.GuildID, user, id)
				}
				if err != nil {
					log.Printf("japanese role %s %s: %v", g.GuildID, user, err)
				}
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

// commandList: the commands as they are registered: with Japanese descriptions.
func (b *Bot) commandList() []*discordgo.ApplicationCommand {
	if b.cfg().JapaneseOff {
		return commands
	}
	return jaDescribe(commands)
}

// matchJALine: jaLine for a match post: what a player can do on it now ("" = nothing, or nobody reads Japanese).
func (b *Bot) matchJALine(m *Match) string {
	line, r := "", m.Report
	switch {
	case r.ContestOpen():
		line = jaPostLines.asked
	case r.State == StateFinal && (r.FinalBy == FinalByServer || r.FinalBy == FinalByModded) && !m.AutoWindowDone && r.contestLeft() && !noBattlePlayed(m):
		line = jaPostLines.contest
	case r.State == StatePending:
		line = jaPostLines.whoWon
	case r.State == StateWaiting && !r.Mismatch():
		line = jaPostLines.waiting
	}
	if line == "" {
		return ""
	}
	return b.jaLine(line, m.A, m.B)
}
