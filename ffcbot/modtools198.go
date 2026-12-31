package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Mod tools that were commands to type: two accounts on one console, a missed match, the proof for a lost friend code, and
// taking a moved account or a given friend code back. Mods only, checked on every press (onB57Component); an id that ends
// in a mod works for that mod only, the others (a public mod-log line, the Review answer) for any mod.
//
//	x57:pk:<mod>                       two accounts picked: two people or one person?
//	x57:pa|ps:<a>:<b>:<mod>            … two people (allow the pair) | one person
//	x57:ma:<mod>                       Add a match: the two players picked
//	x57:mw:<a>:<b>:<mod>               … when (then the who-won card, fix58.go)
//	x57:mb:<from>:<to>                 Move it back: the move preview the other way round
//	x57:to:<mod>                       Turn something off: what (turnoff198.go)
//	x57:ru:<ref>                       Undo under a friend code given back
//	x57:rp:<ref>                       Ask for proof
//	x57:rq:<ref>:<mod>                 … the save
//	x57:rw:<ref>:<save>:<mod>          … who asked
//	x57:rc:<ref>:<save>:<player>:<mod> … the channel

// onModTools198 handles the parts of an x57 id that onModTools doesn't know.
func (b *Bot) onModTools198(i *discordgo.InteractionCreate, g *GuildConfig, parts []string) {
	mod := i.Member.User.ID
	num := func(k int) int64 {
		n, err := strconv.ParseInt(parts[k], 10, 64)
		if err != nil || n <= 0 || n > 0xFFFFFFFF {
			return 0
		}
		return n
	}
	stale := func() { b.replyEphemeral(i, StaleButtonText) }
	switch parts[0] {
	case "pk", "ma":
		pa, pb, ok := pickedTwo(i)
		switch {
		case !ok:
			stale()
		case parts[0] == "ma" && PlayedIn(mod, pa, pb):
			b.replyEphemeral(i, OwnMatchText)
		case parts[0] == "ma":
			b.addMatchWhen(i, pa, pb)
		case PlayedIn(mod, pa, pb):
			b.replyEphemeral(i, OwnPairText)
		default:
			b.respondComps(i, fmt.Sprintf("**%s and %s**\nTwo people: their matches are rated. One person: they aren't.", mention(pa), mention(pb)),
				withModMenu([]discordgo.MessageComponent{discordgo.ActionsRow{Components: pairChoice(pa, pb, mod, "Two people", "One person")}}, "pairs"))
		}
	case "pa", "ps":
		pa, pb := parts[1], parts[2]
		switch {
		case !digitsOnly(pa) || !digitsOnly(pb) || pa == pb:
			stale()
		case PlayedIn(mod, pa, pb):
			b.replyEphemeral(i, OwnPairText)
		case parts[0] == "ps":
			b.deferPrivate(i)
			b.cmdSamePerson(i, g, ratingSameSub, pa, pb)
		default:
			b.deferPrivate(i)
			if b.markedOne(pa, pb) {
				b.showPairs(i, g, 0, pa, "They're marked as one person. Select **Remove** first.", 0)
				return
			}
			b.setAllowedPair(i, g, true, pa, pb)
		}
	case "mw":
		at, err := strconv.ParseInt(pickedValue(i), 10, 64)
		switch {
		case err != nil || !digitsOnly(parts[1]) || !digitsOnly(parts[2]) || parts[1] == parts[2] || b.store == nil:
			stale()
		case PlayedIn(mod, parts[1], parts[2]):
			b.replyEphemeral(i, OwnMatchText)
		default:
			b.startEnterCard(i, g, parts[1], parts[2], time.Unix(at, 0), "")
		}
	case "mb":
		switch {
		case !digitsOnly(parts[1]) || !digitsOnly(parts[2]) || parts[1] == parts[2]:
			stale()
		case PlayedIn(mod, parts[1], parts[2]):
			b.replyEphemeral(i, OwnTransferText)
		default:
			b.deferPrivate(i)
			b.transferPrompt(i, parts[1], parts[2], mod)
		}
	case "to":
		b.deferPrivate(i)
		b.turnOffPicked(i, g, pickedValue(i))
	case "ru":
		if ref := num(1); ref > 0 {
			b.askRestoreUndo(i, ref)
		} else {
			stale()
		}
	case "rp":
		if ref := num(1); ref > 0 {
			b.proofSave(i, ref)
		} else {
			stale()
		}
	case "rq":
		pid, err := strconv.ParseUint(pickedValue(i), 10, 32)
		if num(1) == 0 || err != nil || pid == 0 {
			stale()
			return
		}
		text, comps := proofWho(num(1), uint32(pid), mod)
		b.respondComps(i, text, comps)
	case "rw":
		player := pickedValue(i)
		if num(1) == 0 || num(2) == 0 || player == "" {
			stale()
			return
		}
		b.respondComps(i, fmt.Sprintf("**Ask %s for proof**\nPick the channel for the steps (one they can see).", mention(player)),
			[]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
				MenuType: discordgo.ChannelSelectMenu, CustomID: fmt.Sprintf("%src:%s:%s:%s:%s", b57Prefix, parts[1], parts[2], player, mod),
				Placeholder: "The channel", ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText}}}}})
	case "rc":
		ch := pickedValue(i)
		if num(1) == 0 || num(2) == 0 || !digitsOnly(parts[3]) || ch == "" {
			stale()
			return
		}
		b.deferPrivate(i)
		b.startProof(i, g, num(1), uint32(num(2)), parts[3], ch)
	default:
		stale()
	}
}

// OwnPairText: a mod never decides about a pair they are in.
const OwnPairText = "That's your own pair, so another mod has to do this."

// pickedTwo: the two members of a menu that takes exactly two.
func pickedTwo(i *discordgo.InteractionCreate) (string, string, bool) {
	if i.Type != discordgo.InteractionMessageComponent {
		return "", "", false
	}
	vs := i.MessageComponentData().Values
	if len(vs) != 2 || vs[0] == vs[1] || !digitsOnly(vs[0]) || !digitsOnly(vs[1]) {
		return "", "", false
	}
	return vs[0], vs[1], true
}

// twoAccountsRow: a member menu that takes exactly two.
func twoAccountsRow(kind, mod string) discordgo.MessageComponent {
	two := 2
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{MenuType: discordgo.UserSelectMenu,
		CustomID: b57Prefix + kind + ":" + mod, Placeholder: "Pick the two accounts", MinValues: &two, MaxValues: two}}}
}

// pairChoice: the two buttons that settle a pair.
func pairChoice(pa, pb, mod, two, one string) []discordgo.MessageComponent {
	btn := func(kind, text string) discordgo.MessageComponent {
		return discordgo.Button{Label: label(text), Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%s%s:%s:%s:%s", b57Prefix, kind, pa, pb, mod)}
	}
	return []discordgo.MessageComponent{btn("pa", two), btn("ps", one)}
}

// SameOriginButtons: a row per pair on one console (the first originShown), not for the mod's own pair.
func SameOriginButtons(r IntegrityReport, mod string, name func(string) string) []discordgo.MessageComponent {
	var out []discordgo.MessageComponent
	for _, p := range r.SameOrigin {
		if len(out) == originShown {
			break
		}
		if PlayedIn(mod, p.A, p.B) {
			continue
		}
		who := truncRunes(name(p.A), 25) + " + " + truncRunes(name(p.B), 25)
		out = append(out, discordgo.ActionsRow{Components: pairChoice(p.A, p.B, mod, who+": allow", who+": one person")})
	}
	return out
}

func (b *Bot) markedOne(pa, pb string) bool {
	if b.store == nil {
		return false
	}
	ctx, cancel := b.ctx()
	defer cancel()
	same, err := b.store.SamePersonPairs(ctx)
	return err == nil && same[pairKey(pa, pb)]
}

// ---------------------------------------------------------------- Add a match

// addMatchStart: the tool: who played.
func (b *Bot) addMatchStart(i *discordgo.InteractionCreate) {
	b.respondComps(i, "**Add a match**\nWho played? Both need to be **Ranked**. Up to 7 days ago."+modHint("missing"),
		withModMenu([]discordgo.MessageComponent{twoAccountsRow("ma", i.Member.User.ID)}, "missing"))
}

// enterTimes: the times to pick from: the command's suggestions, then 8 PM of the days before.
func enterTimes(now time.Time, loc *time.Location) []WhenPreset {
	out := PastWhenPresets(now, loc)
	l := now.In(loc)
	for d := 2; d < 7; d++ {
		t := time.Date(l.Year(), l.Month(), l.Day()-d, 20, 0, 0, 0, loc)
		out = append(out, WhenPreset{fmt.Sprintf("%d days ago", d), t})
	}
	seen := map[int64]bool{} // Discord refuses a menu that has a value twice
	return slices.DeleteFunc(out, func(p WhenPreset) bool {
		dup := seen[p.At.Unix()]
		seen[p.At.Unix()] = true
		return dup
	})
}

// addMatchWhen: the second step.
func (b *Bot) addMatchWhen(i *discordgo.InteractionCreate, pa, pb string) {
	var opts []discordgo.SelectMenuOption
	for _, p := range enterTimes(b.now(), b.zone()) {
		opts = append(opts, discordgo.SelectMenuOption{Label: p.Label, Description: whenShort(p.At, b.zone()), Value: strconv.FormatInt(p.At.Unix(), 10)})
	}
	b.respondComps(i, fmt.Sprintf("**Add a match: %s vs %s**\nWhen did they play? About is fine; the day counts.", mention(pa), mention(pb)),
		withModMenu([]discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
			MenuType: discordgo.StringSelectMenu, CustomID: fmt.Sprintf("%smw:%s:%s:%s", b57Prefix, pa, pb, i.Member.User.ID), Placeholder: "When did they play?", Options: opts}}}}, "missing"))
}

// ---------------------------------------------------------------- taking back a move or a friend code

// MoveBackRow: under a move onto an account that was empty.
func MoveBackRow(from, to string) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Move it back", Style: discordgo.SecondaryButton, CustomID: b57Prefix + "mb:" + from + ":" + to}}}}
}

// RestoreUndoRow: under a friend code given back.
func RestoreUndoRow(ref int64) []discordgo.MessageComponent {
	return []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "Undo", Style: discordgo.SecondaryButton, CustomID: fmt.Sprintf("%sru:%d", b57Prefix, ref)}}}}
}

// ---------------------------------------------------------------- Ask for proof

// proofSaves: the saves of r that can get the code.
func proofSaves(r RestoreReview) []RestoreCandidate {
	var out []RestoreCandidate
	for _, c := range r.Candidates {
		if c.ProfileCreatedAt != nil && !c.HasPlayed && len(out) < 25 {
			out = append(out, c)
		}
	}
	return out
}

// proofSave: Ask for proof: which save (not asked when there is only one).
func (b *Bot) proofSave(i *discordgo.InteractionCreate, ref int64) {
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		b.editReplyComps(i, restoreErrorText(err, ref, 0), nil)
		return
	}
	k := slices.IndexFunc(rs, func(r RestoreReview) bool { return r.ID == ref })
	if k < 0 {
		b.editReplyComps(i, RestoreClosedText, nil)
		return
	}
	cs := proofSaves(rs[k])
	switch len(cs) {
	case 0:
		b.editReplyComps(i, "No save of "+refText(ref)+" can get the code.", nil)
	case 1:
		text, comps := proofWho(ref, cs[0].ThrowawayProfileID, mod)
		b.editReplyComps(i, text, comps)
	default:
		var opts []discordgo.SelectMenuOption
		for _, c := range cs {
			opts = append(opts, discordgo.SelectMenuOption{Label: label(RestoreProfileChoiceName(c, b.zone())), Value: strconv.FormatUint(uint64(c.ThrowawayProfileID), 10)})
		}
		b.editReplyComps(i, "**Ask for proof** ("+refText(ref)+")\nWhich save?", []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: fmt.Sprintf("%srq:%d:%s", b57Prefix, ref, mod), Placeholder: "The save", Options: opts}}}})
	}
}

// proofWho: the step after the save.
func proofWho(ref int64, pid uint32, mod string) (string, []discordgo.MessageComponent) {
	return "**Ask for proof** (" + refText(ref) + ")\nWho asked for the code?", []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{MenuType: discordgo.UserSelectMenu, CustomID: fmt.Sprintf("%srw:%d:%d:%s", b57Prefix, ref, pid, mod), Placeholder: "The player"}}}}
}

// startProof opens the check of save pid for player and posts the steps in channel (deferred; `/mod restore check` and Ask
// for proof).
func (b *Bot) startProof(i *discordgo.InteractionCreate, g *GuildConfig, ref int64, pid uint32, player, channel string) {
	mod := i.Member.User.ID
	ctx, cancel := b.ctx()
	defer cancel()
	st, err := b.api.StartRestoreCheck(ctx, ref, pid, player, mod)
	if err != nil {
		var ae *APIError
		text := restoreErrorText(err, ref, pid)
		switch {
		case notOffered(err):
			text = "The game server can't do this yet. Nothing changed. Tell @totomam."
		case errors.As(err, &ae) && ae.Code == "too_many_checks":
			text = refText(ref) + " has 5 checks open. Wait for one to finish (10 minutes)."
		}
		b.editReplyComps(i, text, nil)
		return
	}
	msg, err := b.postMessage(channel, &discordgo.MessageSend{
		Content: RestoreCheckPublicText(ref, player, st), AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{player}}})
	if err != nil {
		log.Printf("restore check post: %v", err)
		b.editReplyComps(i, fmt.Sprintf("The check is open, but the bot couldn't post in <#%s>. Give %s this code to add in the game, then connect, "+
			"before %s: `%s`.", channel, mention(player), ts(st.ExpiresAt, "t"), fmtFC(st.ChallengeCode)), nil)
		return
	}
	log.Printf("mod %s started ownership check %d for restore review %s", mod, st.CheckID, refText(ref))
	b.saveModAct(ctx, ModAction{At: b.now(), Mod: mod, Guild: g.GuildID, Kind: ActRestore, Target: refText(ref), A: player, // nothing changed: no post
		Summary: fmt.Sprintf("%s asked %s to prove that a save is theirs (restore request `%s`).", mention(mod), mention(player), refText(ref))})
	b.pokeDashboard()
	b.editReplyComps(i, fmt.Sprintf("Posted the steps in <#%s> for %s (10 minutes). **Review** on the **Mod dashboard** shows the result.\n"+
		"-# A check shows which console the player controls, not who owns the old friend code.", channel, mention(player)), nil)
	msgID := msg.ID
	go b.watchCheck(st, func(o OwnerCheck) {
		text := RestoreCheckStatusText(ref, player, st, o)
		if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{Channel: channel, ID: msgID, Content: &text,
			AllowedMentions: noMentions()}); err != nil {
			log.Printf("restore check edit: %v", err)
		}
	})
}

// RestoreClosedText: a request that isn't waiting any more.
const RestoreClosedText = "That request is already closed (the code was given back, or a mod closed it)."

// modActComps is modAct with comps under the line of an action the Undo button can't take back (a move, a friend code).
func (b *Bot) modActComps(ctx context.Context, act ModAction, text string, comps []discordgo.MessageComponent) {
	act.Summary = text
	if act.At.IsZero() {
		act.At = b.now()
	}
	b.saveModAct(ctx, act)
	for _, g := range b.guildList() {
		b.modLogC(ctx, g.GuildID, text, comps)
	}
}
