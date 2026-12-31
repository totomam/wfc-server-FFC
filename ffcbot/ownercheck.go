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
//   - /restore check ref:R-n profile:<candidate> player:@user (mods of any approved server, batch 21): the steps are posted in the
//     channel the mod uses, pinging only that player, with the R-code and the code (never the candidate profile or
//     the typed friend code); the post is edited as the check moves. /restore list and the resolve prompt show
//     each candidate's checks. A console stuck in error 60000 can only show "connected" (weaker; see the server).
//
// No DMs, no bot database: a check lives on the game server; if the bot restarts mid-check, the post stops updating
// but /restore list still shows the result. A linked profile needs no check: /link's challenge already proved it.

var ownerPollEvery = 30 * time.Second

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

// watchCheck polls a check every ownerPollEvery and calls update on each change of state, until it is verified or
// past its window (plus one poll).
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
		return iconPrefix("ui_check") + fmt.Sprintf("check for %s: proof strong (they added the check code%s)", who, at) // batch 53 (wording audit M49)
	case "connected":
		old := ""
		if o.PresentedOld {
			old = "; its save asked for the friend code they typed"
		}
		return iconPrefix("ui_online") + fmt.Sprintf("check for %s: proof weak (their console only connected, %s%s)", who,
			plural(o.LoginCount, "time", "times"), old)
	case "pending":
		return iconPrefix("ui_timer") + fmt.Sprintf("check for %s open until %s, nothing seen yet", who, ts(o.ExpiresAt, "t"))
	}
	return iconPrefix("ui_timer") + fmt.Sprintf("check for %s expired: nothing seen", who)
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
	// Batch 53 (wording audit M48): what it is for, in the player's words.
	return fmt.Sprintf("%s: to get your old friend code back (%s), show this save is yours. By %s (%s):\n"+
		"1. In the game, add this friend code to your friend roster:\n"+
		"# %s\n"+
		"2. Go online from the Wi-Fi menu. Error 60000 is normal here: it still counts.\n"+
		"-# This post updates itself. You can delete the friend after.",
		mention(player), refText(ref), ts(st.ExpiresAt, "t"), ts(st.ExpiresAt, "R"), fmtFC(st.ChallengeCode))
}

// RestoreCheckStatusText: the same post once something was seen or the time is up (edits never ping).
func RestoreCheckStatusText(ref int64, player string, st OwnerCheckStart, o OwnerCheck) string {
	switch o.State {
	case "verified":
		return iconPrefix("ui_check") + fmt.Sprintf("%s: the code for request %s was added in the game. A mod takes it from here.", mention(player), refText(ref))
	case "connected":
		return RestoreCheckPublicText(ref, player, st) + "\n" + iconPrefix("ui_online") + "Your console connected. If you can, add the code too and go online again " +
			"(a stronger check). A mod takes it from here."
	case "pending":
		return RestoreCheckPublicText(ref, player, st)
	}
	return iconPrefix("ui_timer") + fmt.Sprintf("%s: the check for request %s ended without seeing your console. Ask the mod for a new one.", mention(player), refText(ref))
}

// restoreCheck: /restore check (the mod gate is the caller's).
func (b *Bot) restoreCheck(i *discordgo.InteractionCreate, ref int64, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	pid := optInt(opts, "profile")
	playerID := optUserID(opts, "player")
	if pid <= 0 || pid > 0xFFFFFFFF || playerID == "" {
		b.replyEphemeral(i, "Pick the save in `profile:` (`/mod restore list` shows them) and who asked in `player:`. "+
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
			b.editReply(i, "The game server can't do this yet. Nothing changed. Tell @totomam.")
		case errors.As(err, &ae) && ae.Code == "too_many_checks":
			b.editReply(i, refText(ref)+" has 5 checks open. Wait for one to finish (10 minutes).")
		default:
			b.editReply(i, restoreErrorText(err, ref, uint32(pid)))
		}
		return
	}
	msg, err := b.postMessage(i.ChannelID, &discordgo.MessageSend{
		Content: RestoreCheckPublicText(ref, playerID, st), AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{playerID}}})
	if err != nil {
		log.Printf("restore check post: %v", err)
		b.editReply(i, fmt.Sprintf("The check is open, but the bot couldn't post here. Give %s this code to add in the game, then connect, "+
			"before %s: `%s`.", mention(playerID), ts(st.ExpiresAt, "t"), fmtFC(st.ChallengeCode)))
		return
	}
	log.Printf("mod %s started ownership check %d for restore review %s", mod, st.CheckID, refText(ref))
	b.modAct(ctx, true, ModAction{Mod: mod, Kind: ActRestore, Target: refText(ref), A: playerID}, fmt.Sprintf("%s asked %s to prove that a save is theirs (restore request `%s`).", mention(mod), mention(playerID), refText(ref)))
	b.editReply(i, fmt.Sprintf("Posted the steps for %s here (10 minutes). The post updates itself; `/mod restore list` shows the result.\n"+
		"-# A check shows which console the player controls, not who owns the old friend code.", mention(playerID)))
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
		return "\nNot proved yet: `/mod restore check` lets the player prove that this save is theirs."
	}
	return "\nProof: " + PlainCheckLine(mine[0])
}

// PlainCheckLine: an ownership check in a few plain words (batch 43; OwnerCheckLine has the details for /mod restore
// list).
func PlainCheckLine(o OwnerCheck) string {
	switch o.State {
	case "verified":
		return iconText("ui_check", "proved: their console added the check code")
	case "connected":
		return "their console went online during the check (weaker proof)"
	case "pending":
		return "check running until " + ts(o.ExpiresAt, "t")
	}
	return "check expired, nothing seen"
}
