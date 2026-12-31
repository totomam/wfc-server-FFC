package main

import (
	"context"
	"fmt"
	"log"

	"github.com/bwmarrin/discordgo"
)

// /mod rating allow-pair|remove-pair (batch 42, rules42.go): the allow-list for the same console / same home
// connection rule (siblings, friends on one Wi-Fi). Any mod; every change goes to the mod log. It only lifts that
// rule: the daily and weekly caps still apply. Sessions already final keep their rated status (elo.go: frozen).

const (
	ratingGroup     = "rating"
	ratingAllowSub  = "allow-pair"
	ratingRemoveSub = "remove-pair"
)

func init() {
	pairOpts := func() []*discordgo.ApplicationCommandOption {
		return []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionUser, Name: "a", Description: "One player", Required: true},
			{Type: discordgo.ApplicationCommandOptionUser, Name: "b", Description: "The other player", Required: true},
		}
	}
	modCommand.Options = append(modCommand.Options, &discordgo.ApplicationCommandOption{
		Type: discordgo.ApplicationCommandOptionSubCommandGroup, Name: ratingGroup,
		Description: "Two accounts on one console or Wi-Fi: allow, mark as one person, take their matches out",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionSubCommand, Name: ratingAllowSub,
				Description: "Two people on one console or home Wi-Fi: their matches are rated", Options: pairOpts()},
			{Type: discordgo.ApplicationCommandOptionSubCommand, Name: ratingRemoveSub,
				Description: "Stop allowing a pair", Options: pairOpts()},
			// Batch 48 (batch48.go):
			{Type: discordgo.ApplicationCommandOptionSubCommand, Name: ratingSameSub,
				Description: "Two accounts are one person: their matches are never rated", Options: pairOpts()},
			{Type: discordgo.ApplicationCommandOptionSubCommand, Name: ratingNotSameSub,
				Description: "Undo same-person for a pair", Options: pairOpts()},
			{Type: discordgo.ApplicationCommandOptionSubCommand, Name: ratingVoidSub,
				Description: "A pair's open matches and results from the last 7 days don't count", Options: pairOpts()},
		}})
}

// RatingPairReply: the mod's reply (at most 2 lines). allow: allow-pair; changed: the list changed.
func RatingPairReply(a, b string, allow, changed bool) string {
	switch {
	case allow && changed:
		return fmt.Sprintf("Matches of %s and %s from one console or home Wi-Fi are rated now.\nThe daily and weekly limits still apply.", mention(a), mention(b))
	case allow:
		return fmt.Sprintf("%s and %s were already allowed.", mention(a), mention(b))
	case changed:
		return fmt.Sprintf("Removed: matches of %s and %s from one console or home Wi-Fi won't be rated again.", mention(a), mention(b))
	}
	return fmt.Sprintf("%s and %s weren't on the list.", mention(a), mention(b))
}

// cmdRatingPair: /mod rating <sub> a b.
func (b *Bot) cmdRatingPair(i *discordgo.InteractionCreate, g *GuildConfig, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	if len(opts) != 1 {
		b.replyEphemeral(i, "Pick a subcommand.") // Batch 52 (bot audit B13/M14): was no answer
		return
	}
	pa, pb := optUserID(opts[0].Options, "a"), optUserID(opts[0].Options, "b")
	if pa == "" || pb == "" || pa == pb {
		b.replyEphemeral(i, "Pick two different players.")
		return
	}
	if PlayedIn(i.Member.User.ID, pa, pb) { // batch 50 (bot audit M1): never about a mod's own pair
		b.replyEphemeral(i, "That's your own pair, so another mod has to do this.")
		return
	}
	switch opts[0].Name {
	case ratingSameSub, ratingNotSameSub, ratingVoidSub, ratingAllowSub, ratingRemoveSub:
	default:
		b.replyEphemeral(i, "Pick a subcommand.") // Batch 52 (bot audit M14): was no answer
		return
	}
	// Batch 51 (bot audit M2): deferred first; the mod-log posts, the re-renders and the head-mod check (REST
	// lookups) can take longer than Discord's 3 s. Every answer below is an edit of this private reply.
	b.defer_(i, true)
	switch opts[0].Name { // batch 48 (batch48.go)
	case ratingSameSub, ratingNotSameSub:
		b.cmdSamePerson(i, g, opts[0].Name, pa, pb)
	case ratingVoidSub:
		b.cmdVoidPair(i, g, pa, pb)
	default:
		b.setAllowedPair(i, g, opts[0].Name == ratingAllowSub, pa, pb)
	}
}

// setAllowedPair puts a pair on the allow-list or takes it off, for the mod of the deferred interaction (never their own
// pair: the callers check).
func (b *Bot) setAllowedPair(i *discordgo.InteractionCreate, g *GuildConfig, allow bool, pa, pb string) {
	if b.store == nil {
		b.editReplyComps(i, "Couldn't save that. Try again.", nil)
		return
	}
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	var changed bool
	var err error
	if allow {
		changed, err = b.store.AllowPair(ctx, pa, pb, mod, b.now())
	} else {
		changed, err = b.store.RemovePair(ctx, pa, pb)
	}
	if err != nil {
		log.Printf("rating pair: %v", err)
		b.editReplyComps(i, "Couldn't save that. Try again.", nil)
		return
	}
	var undo int64
	if changed {
		verb, kind := "allowed %s and %s: their matches from one console or home Wi-Fi are rated", ActAllowPair
		if !allow {
			verb, kind = "took %s and %s off the allowed pairs", ActRemovePair
		}
		undo = b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: kind, A: pa, B: pb, Before: onSnap(!allow), After: onSnap(allow)}, // batch 57
			fmt.Sprintf("%s "+verb+" (in %s).", mention(mod), mention(pa), mention(pb), b.serverLabel(g.GuildID)))
		b.rerenderPair(ctx, pa, pb) // the open posts' note follows the list
	}
	b.editReplyComps(i, RatingPairReply(pa, pb, allow, changed), withModUndo(nil, undo))
}

// rerenderPair edits the open posts of the pair (their "won't count" note).
func (b *Bot) rerenderPair(ctx context.Context, pa, pb string) {
	open, err := b.store.OpenMatches(ctx)
	if err != nil {
		return
	}
	for _, m := range open {
		if pairKey(m.A, m.B) == pairKey(pa, pb) && m.SameOrigin {
			b.render(ctx, m)
		}
	}
}
