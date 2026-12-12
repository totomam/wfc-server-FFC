package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Ownership checks (batch 14; owner: prove console ownership without DMs; wwfc FFC.md "Ownership checks"). The game
// server hands out a one-time "friend bot" code; the player adds it in the game and connects, and the server sees the
// DS's friend sync (addbuddy) from that profile. The bot only asks and shows the steps; every check is the server's.
//
//   - /verify [friend_code]: a linked player re-proves one of their profiles -> "✅ verified owner" (/code). Links
//     made with /link are verified already; links moved by /transfer or a restore are not. Ephemeral steps, edited
//     in place every ownerPollEvery until the code is seen or the 10 minutes are up.
//   - /restore-review action:Check profile:<candidate> player:@user (main-server mods): the steps are posted in the
//     channel the mod uses, pinging only that player, with the R-code and the code (never the candidate profile or
//     the typed friend code); the post is edited as the check moves. /restore-reviews and the resolve prompt show
//     each candidate's checks. A console stuck in error 60000 can only show "connected" (weaker; see the server).
//
// No DMs, no bot database: a check lives on the game server; if the bot restarts mid-check, the post stops updating
// but /restore-reviews (or /verify, /code) still show the result.

var ownerPollEvery = 30 * time.Second

var verifyCommand = &discordgo.ApplicationCommand{Name: "verify", Description: "Prove in the game that a linked profile is yours (✅ verified owner)",
	Options: []*discordgo.ApplicationCommandOption{
		{Type: discordgo.ApplicationCommandOptionString, Name: "friend_code", Description: "Which profile (needed when you linked more than one)"},
	}}

// OwnerCheckStart is the server's answer to owner_check/start.
type OwnerCheckStart struct {
	CheckID       int64     `json:"check_id"`
	Kind          string    `json:"kind"`
	ProfileID     uint32    `json:"profile_id"`
	Name          string    `json:"name"`
	ChallengeCode string    `json:"challenge_code"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// OwnerCheck is one check's state: verified (the code was added) | connected (restore: the candidate's console
// logged in during the window) | pending | expired.
type OwnerCheck struct {
	CheckID      int64      `json:"check_id"`
	Kind         string     `json:"kind"`
	DiscordID    string     `json:"discord_id"`
	ProfileID    uint32     `json:"profile_id"`
	Ref          string     `json:"ref"`
	StartedBy    string     `json:"started_by"`
	State        string     `json:"state"`
	ExpiresAt    time.Time  `json:"expires_at"`
	FriendAt     *time.Time `json:"friend_at"`
	LoginAt      *time.Time `json:"login_at"`
	LoginCount   int        `json:"login_count"`
	PresentedOld bool       `json:"presented_old"`
}

func (a *ServerAPI) StartVerifyCheck(ctx context.Context, discordID, friendCode string) (OwnerCheckStart, error) {
	var out OwnerCheckStart
	err := a.do(ctx, "POST", "/api/ffc/bot/owner_check/start", map[string]string{"kind": "verify", "discord_id": discordID, "friend_code": friendCode}, &out)
	return out, err
}

func (a *ServerAPI) StartRestoreCheck(ctx context.Context, ref int64, pid uint32, playerID, modID string) (OwnerCheckStart, error) {
	var out OwnerCheckStart
	err := a.do(ctx, "POST", "/api/ffc/bot/owner_check/start",
		map[string]any{"kind": "restore", "discord_id": playerID, "mod_id": modID, "ref": ref, "profile_id": pid}, &out)
	return out, err
}

func (a *ServerAPI) OwnerCheck(ctx context.Context, id int64) (OwnerCheck, error) {
	var out OwnerCheck
	err := a.do(ctx, "GET", "/api/ffc/bot/owner_check/status?id="+strconv.FormatInt(id, 10), nil, &out)
	return out, err
}

// OwnerChecks: the restore checks of reviews refs, newest first.
func (a *ServerAPI) OwnerChecks(ctx context.Context, refs []int64) ([]OwnerCheck, error) {
	var out struct {
		Checks []OwnerCheck `json:"checks"`
	}
	if len(refs) == 0 {
		return nil, nil
	}
	parts := make([]string, len(refs))
	for k, r := range refs {
		parts[k] = strconv.FormatInt(r, 10)
	}
	err := a.do(ctx, "GET", "/api/ffc/bot/owner_checks?refs="+url.QueryEscape(strings.Join(parts, ",")), nil, &out)
	return out.Checks, err
}

// notOffered: the game server predates the ownership checks (its 404 carries no error code).
func notOffered(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == 404 && ae.Code == ""
}

func verifyErrorText(err error) string {
	var ae *APIError
	if !errors.As(err, &ae) {
		return "The game server didn't answer. Try again in a minute."
	}
	switch {
	case notOffered(err):
		return "The game server doesn't offer /verify yet (it needs its batch 14 update)."
	case ae.Code == "not_linked":
		return "That profile isn't linked to you. Use /link first."
	case ae.Code == "too_many_checks":
		return "You have 3 checks open. Finish one or wait 10 minutes."
	case ae.Code == "bad_friend_code":
		return "That isn't the friend code of one of your linked profiles."
	case ae.Code == "no_free_challenge":
		return "The server ran out of check codes. Please tell a mod."
	}
	return "The game server refused that (" + ae.Code + ")."
}

// VerifyStepsText: the ephemeral /verify steps.
func VerifyStepsText(name string, st OwnerCheckStart) string {
	return fmt.Sprintf("**Prove that %s is yours: 2 steps, until %s (%s)**\n"+
		"**1.** In Fossil Fighters: Champions, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"**2.** Connect to Nintendo Wi-Fi Connection from the game's Wi-Fi menu (reaching the online menu is enough).\n"+
		"This message updates itself every 30 seconds. The code works only for this profile and only now. The friend "+
		"never comes online; delete it from your roster afterwards.",
		bold(name), ts(st.ExpiresAt, "t"), ts(st.ExpiresAt, "R"), fmtFC(st.ChallengeCode))
}

// VerifyResultText: the /verify reply once the check is over (or still open).
func VerifyResultText(name string, st OwnerCheckStart, o OwnerCheck) string {
	switch o.State {
	case "verified":
		return fmt.Sprintf("✅ %s is verified: your console added the code. `/code` shows it as ✅ verified owner. "+
			"You can delete that friend from your roster now.", bold(name))
	case "pending":
		return VerifyStepsText(name, st)
	}
	return "⌛ Time's up: the code wasn't seen. Run /verify again for a new code (add it in the game, then connect)."
}

func bold(name string) string {
	if strings.TrimSpace(name) == "" {
		return "your profile"
	}
	return "**" + escapeName(name) + "**"
}

func (b *Bot) cmdVerify(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	user := i.Member.User.ID
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.editReply(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if len(ps) == 0 {
		b.editReply(i, "You haven't linked a profile yet. Use /link with your friend code first (that proves it too).")
		return
	}
	p, msg := pickProfile(ps, optString(opts, "friend_code"))
	if p == nil {
		b.editReply(i, msg)
		return
	}
	st, err := b.api.StartVerifyCheck(ctx, user, p.FriendCode)
	if err != nil {
		if !notOffered(err) {
			log.Printf("verify start: %v", err)
		}
		b.editReply(i, verifyErrorText(err))
		return
	}
	b.editReply(i, VerifyStepsText(p.Name, st))
	name := p.Name
	go b.watchCheck(st, func(o OwnerCheck) { b.editReply(i, VerifyResultText(name, st, o)) })
}

// watchCheck polls a check every ownerPollEvery and calls update on each change of state, until it is verified or
// past its window (plus one poll). The ephemeral /verify reply can be edited for 15 minutes; the window is 10.
func (b *Bot) watchCheck(st OwnerCheckStart, update func(OwnerCheck)) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("panic in check watcher: %v", r)
		}
	}()
	deadline := st.ExpiresAt.Add(ownerPollEvery)
	last := "pending"
	tk := time.NewTicker(ownerPollEvery)
	defer tk.Stop()
	for range tk.C {
		ctx, cancel := b.ctx()
		o, err := b.api.OwnerCheck(ctx, st.CheckID)
		cancel()
		var ae *APIError
		switch {
		case errors.As(err, &ae) && ae.Status == 404:
			return
		case err == nil && o.State != last:
			last = o.State
			update(o)
		}
		if last == "verified" || last == "expired" || b.now().After(deadline) {
			return
		}
	}
}

// ---------------------------------------------------------------- restore reviews

// OwnerCheckLine: one check, for mods (ephemeral; the mention renders without a ping).
func OwnerCheckLine(o OwnerCheck) string {
	who := mention(o.DiscordID)
	switch o.State {
	case "verified":
		at := ""
		if o.FriendAt != nil {
			at = " " + ts(*o.FriendAt, "f")
		}
		return fmt.Sprintf("✅ check for %s: this console added the check code%s (strong: only this profile's console, after seeing the code)", who, at)
	case "connected":
		old := ""
		if o.PresentedOld {
			old = "; its save asked for the typed friend code's profile"
		}
		return fmt.Sprintf("📶 check for %s: this console connected during the check, %d time(s)%s (weaker: any connect of this console counts, "+
			"whoever is behind it)", who, o.LoginCount, old)
	case "pending":
		return fmt.Sprintf("⏳ check for %s open until %s, nothing seen yet", who, ts(o.ExpiresAt, "t"))
	}
	return fmt.Sprintf("⌛ check for %s expired: nothing seen", who)
}

// checksFor: the checks of one candidate of review ref ("R-12"), newest first.
func checksFor(cs []OwnerCheck, ref string, pid uint32) []OwnerCheck {
	var out []OwnerCheck
	for _, c := range cs {
		if c.Ref == ref && c.ProfileID == pid {
			out = append(out, c)
		}
	}
	return out
}

// RestoreCheckPublicText: the steps for the player, posted where the mod ran the check. No candidate profile id and
// no typed friend code (mod-only data); the R-code is the player's own.
func RestoreCheckPublicText(ref int64, player string, st OwnerCheckStart) string {
	return fmt.Sprintf("%s: a mod is checking restore %s. Show that the profile is your console, until %s (%s):\n"+
		"**1.** In Fossil Fighters: Champions, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"**2.** Connect to Nintendo Wi-Fi Connection. If the game shows error 60000, that's expected: the attempt still counts.\n"+
		"This post updates itself. The friend never comes online; delete it afterwards.",
		mention(player), refText(ref), ts(st.ExpiresAt, "t"), ts(st.ExpiresAt, "R"), fmtFC(st.ChallengeCode))
}

// RestoreCheckStatusText: the same post once something was seen or the time is up (edits never ping).
func RestoreCheckStatusText(ref int64, player string, st OwnerCheckStart, o OwnerCheck) string {
	switch o.State {
	case "verified":
		return fmt.Sprintf("✅ %s: the code for restore %s was added in the game. A mod takes it from here.", mention(player), refText(ref))
	case "connected":
		return RestoreCheckPublicText(ref, player, st) + "\n📶 Your console connected. If you can, add the code too and connect again " +
			"(that is the stronger check); a mod takes it from here."
	case "pending":
		return RestoreCheckPublicText(ref, player, st)
	}
	return fmt.Sprintf("⌛ %s: the check for restore %s ended without seeing your console. Ask the mod for a new one.", mention(player), refText(ref))
}

// restoreCheck: /restore-review action:Check (the mod gate is the caller's).
func (b *Bot) restoreCheck(i *discordgo.InteractionCreate, ref int64, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	pid := optInt(opts, "profile")
	playerID := optUserID(opts, "player")
	if pid <= 0 || pid > 0xFFFFFFFF || playerID == "" {
		b.replyEphemeral(i, "Check needs `profile:` (the candidate's profile id from `/restore-reviews`) and `player:` (who asked). "+
			"Run it in a channel the player can see: the steps are posted there.")
		return
	}
	mod := i.Member.User.ID
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.api.StartRestoreCheck(ctx, ref, uint32(pid), playerID, mod)
	if err != nil {
		var ae *APIError
		switch {
		case notOffered(err):
			b.editReply(i, "The game server doesn't offer ownership checks yet (it needs its batch 14 update). Nothing changed.")
		case errors.As(err, &ae) && ae.Code == "too_many_checks":
			b.editReply(i, refText(ref)+" has 5 checks open. Wait for one to finish (10 minutes).")
		default:
			b.editReply(i, restoreErrorText(err, ref, uint32(pid)))
		}
		return
	}
	msg, err := b.s.ChannelMessageSendComplex(i.ChannelID, &discordgo.MessageSend{
		Content: RestoreCheckPublicText(ref, playerID, st), AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{playerID}}})
	if err != nil {
		log.Printf("restore check post: %v", err)
		b.editReply(i, fmt.Sprintf("The check is open, but I couldn't post here. Give %s this code to add in the game, then connect, "+
			"before %s: `%s`.", mention(playerID), ts(st.ExpiresAt, "t"), fmtFC(st.ChallengeCode)))
		return
	}
	log.Printf("mod %s started ownership check %d for restore review %s", mod, st.CheckID, refText(ref))
	b.modLogMain(ctx, fmt.Sprintf("🔎 %s started an ownership check for restore review `%s` (player %s).", mention(mod), refText(ref), mention(playerID)))
	b.editReply(i, fmt.Sprintf("Posted the steps for %s here (10 minutes). The post updates itself; `/restore-reviews` shows the result "+
		"under the candidate. A check shows which console the player controls, not who owns the old friend code.", mention(playerID)))
	channel, msgID := i.ChannelID, msg.ID
	go b.watchCheck(st, func(o OwnerCheck) {
		text := RestoreCheckStatusText(ref, playerID, st, o)
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{Channel: channel, ID: msgID, Content: &text,
			AllowedMentions: noMentions()}); err != nil {
			log.Printf("restore check edit: %v", err)
		}
	})
}

// optUserID: a user option's id as Discord sent it (no user lookup).
func optUserID(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	for _, o := range opts {
		if o.Name == name && o.Type == discordgo.ApplicationCommandOptionUser {
			if id, ok := o.Value.(string); ok && id != "" && len(id) <= 20 && strings.Trim(id, "0123456789") == "" {
				return id
			}
		}
	}
	return ""
}

// reviewChecks: the checks of reviews refs; offered=false when the server has none to offer or doesn't answer (the
// lists work without them).
func (b *Bot) reviewChecks(ctx context.Context, refs []int64) (cs []OwnerCheck, offered bool) {
	cs, err := b.api.OwnerChecks(ctx, refs)
	if err != nil {
		if !notOffered(err) {
			log.Printf("owner checks: %v", err)
		}
		return nil, false
	}
	return cs, true
}

// restoreCheckSummary: one line for the resolve prompt (empty when the server has no checks to offer).
func restoreCheckSummary(cs []OwnerCheck, ref int64, pid uint32, offered bool) string {
	if !offered {
		return ""
	}
	mine := checksFor(cs, refText(ref), pid)
	if len(mine) == 0 {
		return "\nOwnership check: none for this profile yet (`action:Check` asks the player to prove it)."
	}
	return "\nOwnership check (latest): " + OwnerCheckLine(mine[0])
}
