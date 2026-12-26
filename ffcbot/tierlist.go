package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/bwmarrin/discordgo"
)

// The vivosaur tier list (batch 22, owner: "Can you also add a tier list command?"; a vivosaur tier list).
//   - /tierlist (public, per-user cooldown like the other public answers): batch 23, the mods' image (below).
//   - /tierlist vivosaur:<name> (autocomplete): that vivosaur's tier, note and last update.
//   - /mod tier-set vivosaur:<name> tier:<label> note:<optional> and /mod tier-remove vivosaur:<name>: mods of ANY
//     approved server (batch 21, CanModerate, like every /mod subcommand). Each change goes to every server's mod
//     log, without pings (modLogAll). The tier option offers the configured labels (autocomplete; anything else is
//     refused).
//   - Names: trimmed, inner spaces collapsed, at most 32 characters, no "@", "<", ">" or backticks (no mentions);
//     unique ignoring case. Autocomplete offers the names already listed plus the optional vivosaur_names config
//     list (the repo has no vivosaur name list: the game's names come from the ROM). Any typed name can be set.
//
// Batch 23 (owner: "Make sure you have the official long and short names of every vivo"; "Mods of the server will
// supply the image"):
//   - The official roster (roster.go) is embedded: a vivosaur is found by its short OR long name, ignoring case, and
//     is stored under its short name (vivosaur_tiers.name). Answers show "**Short** (Long) · #id · **tier** tier",
//     the form of a super evolution and the note. A name that isn't in the roster can still be set by a mod (a typo
//     doesn't block them); the mod's reply says "not in the game's list". vivosaur_names (config) is optional now,
//     still merged into autocomplete.
//   - The tiers are seeded once from the roster (store_batch23.go SeedVivoTiers, at start); /tierlist vivosaur:<name>
//     and the mods' /mod tier-set|tier-remove use them.
//   - /tierlist without a vivosaur posts ONLY the mods' image (/mod tier-image, tierimage.go); with none stored, one
//     private line (tierNoImage). Owner: "I don't want you to print the tierlist as text, just use the image": the
//     batch 22 text pages, their ◀ ▶ buttons and the "Other" group are gone. Every /tierlist answer carries the credit
//     line (tierCredit).
//
// Batch 25 (owner: "We don't need an individual vivo tierlist command, we need to have a stat command instead that can
// also include the tier"): /tierlist vivosaur:<name> is gone; /vivo (vivo.go) shows one vivosaur's stats with its tier
// and note from this list. /tierlist is the image only.

const (
	vivoNameMax     = 32
	vivoNoteMax     = 100
	tierListPrefix  = "tl:" // the ◀ ▶ buttons of a batch 22 text list still on old messages (onTierListButton)
	tierListTitle   = "Vivosaur tier list"
	tierNoImage     = "No tier list image yet. Mods: `/mod tier-image`."
	tierPickTimeout = 2 * time.Second // autocomplete and the public answer can't be deferred long
	tierNotInGame   = "not in the game's list"
	// tierCredit: the community list the seed came from (batch 23, owner); on every /tierlist answer.
	tierCredit = "Tiers: community list by HydraHQ, Sydekic, Charlie, SurrealDestroyer, boots, EchoSpace, Ponyboy · kept by the mods"
)

var tierlistCommand = &discordgo.ApplicationCommand{Name: "tierlist", Description: "The mods' vivosaur tier list picture (one vivosaur: /vivo)"}

var tierSubcommands = []*discordgo.ApplicationCommandOption{
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "tier-set", Description: "Set a vivosaur's tier on /tierlist",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionString, Name: "vivosaur", Description: "The vivosaur", Required: true,
				Autocomplete: true, MaxLength: vivoNameMax},
			{Type: discordgo.ApplicationCommandOptionString, Name: "tier", Description: "The tier", Required: true, Autocomplete: true},
			{Type: discordgo.ApplicationCommandOptionString, Name: "note", Description: "A short note (optional)", MaxLength: vivoNoteMax},
		}},
	{Type: discordgo.ApplicationCommandOptionSubCommand, Name: "tier-remove", Description: "Remove a vivosaur from /tierlist",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionString, Name: "vivosaur", Description: "The vivosaur", Required: true,
				Autocomplete: true, MaxLength: vivoNameMax},
		}},
}

func init() {
	commands = append(commands, tierlistCommand)
	modCommand.Options = append(modCommand.Options, tierSubcommands...)
	modCommand.Options = append(modCommand.Options, tierImageSubcommand) // batch 23: tierimage.go
}

// plainText: s on one line, without the runes in drop and control characters, spaces collapsed, trimmed, at most max
// runes.
func plainText(s, drop string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(drop, r):
			return -1
		case unicode.IsControl(r) || unicode.IsSpace(r):
			return ' '
		case unicode.Is(unicode.Cf, r): // zero-width and direction marks
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

// SanitizeVivoName: a vivosaur name as stored (no mentions, one line, at most 32 characters).
func SanitizeVivoName(s string) string { return plainText(s, "@<>`", vivoNameMax) }

// SanitizeVivoNote: a tier-list note as stored (no mentions, one line, at most 100 characters).
func SanitizeVivoNote(s string) string { return plainText(s, "@<>`", vivoNoteMax) }

// VivoHead: "**Short** (Long) · #id" for a roster vivosaur (batch 23; no "(Long)" when both names are the same),
// else "**name**".
func VivoHead(name string, r *Roster) string {
	v, ok := r.Lookup(name)
	if !ok {
		return "**" + escapeName(name) + "**"
	}
	s := "**" + escapeName(v.Short) + "**"
	if !strings.EqualFold(v.Long, v.Short) {
		s += " (" + escapeName(v.Long) + ")"
	}
	return s + fmt.Sprintf(" · #%d", v.ID)
}

// cmdTierList: /tierlist, the mods' image (batch 25: one vivosaur is /vivo, vivo.go).
func (b *Bot) cmdTierList(i *discordgo.InteractionCreate) {
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't read the tier list. Try again in a minute.")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), tierPickTimeout)
	defer cancel()
	// Batch 23: only the mods' image (tierimage.go); no text list.
	has, err := b.store.HasTierImage(ctx)
	switch {
	case err != nil:
		log.Printf("tier list image: %v", err)
		b.replyEphemeral(i, "Couldn't read the tier list. Try again in a minute.")
	case !has:
		b.replyEphemeral(i, tierNoImage)
	default:
		cancel()
		b.postTierImage(i)
	}
}

// replyEmbedPublic: a public answer with an embed (no pings); the channel's sticky messages follow (batch 19).
func (b *Bot) replyEmbedPublic(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed, comps []discordgo.MessageComponent) {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Embeds: []*discordgo.MessageEmbed{e}, Components: comps, AllowedMentions: noMentions()}}); err != nil {
		log.Printf("public reply: %v", err)
		return
	}
	b.stickyPosted(i.ChannelID)
}

// onTierListButton: ◀ ▶ on a batch 22 text list still in a channel. The text list is gone (batch 23): a private
// pointer to /tierlist instead of a failed interaction.
func (b *Bot) onTierListButton(i *discordgo.InteractionCreate) {
	b.replyEphemeral(i, "The text tier list was replaced by the mods' image: use `/tierlist`, or `/vivo` for one vivosaur.")
}

// cmdTierMod: /mod tier-set and /mod tier-remove (mods of any approved server).
func (b *Bot) cmdTierMod(i *discordgo.InteractionCreate, g *GuildConfig, sub string, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !CanModerate(g, i.Member) {
		b.replyEphemeral(i, onlyModsText(g))
		return
	}
	name, known := roster.Canonical(SanitizeVivoName(optString(opts, "vivosaur"))) // batch 23: stored under the short name
	if b.store == nil {
		b.replyEphemeral(i, "Couldn't save that. Try again.")
		return
	}
	if name == "" {
		b.replyEphemeral(i, fmt.Sprintf("Type a vivosaur name (up to %d characters).", vivoNameMax))
		return
	}
	b.defer_(i, true) // batch 168: the mod-log posts can take longer than Discord waits
	ctx, cancel := b.ctx()
	defer cancel()
	mod := i.Member.User.ID
	if sub == "tier-remove" {
		v, ok, err := b.store.RemoveVivoTier(ctx, name)
		switch {
		case err != nil:
			log.Printf("tier remove: %v", err)
			b.editReply(i, "Couldn't save that. Try again.")
		case !ok:
			b.editReply(i, "**"+escapeName(name)+"** isn't on the tier list.")
		default:
			was := v
			b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTierRemove, Target: v.Name, Before: tierSnap(&was), After: tierSnap(nil)}, // batch 57
				fmt.Sprintf("%s removed **%s** (tier %s) from the tier list (in %s).", mention(mod), escapeName(v.Name),
					escapeName(v.Tier), b.serverLabel(g.GuildID)))
			b.editReply(i, "Removed "+VivoHead(v.Name, roster)+" from the tier list.")
		}
		return
	}
	cfg := b.cfg()
	tier, ok := cfg.TierLabel(optString(opts, "tier"))
	if !ok {
		b.editReply(i, "Pick a tier from the list: "+escapeName(strings.Join(cfg.Tiers(), ", "))+".")
		return
	}
	note := SanitizeVivoNote(optString(opts, "note"))
	var was *VivoTier // batch 57 (M29, M55): what Undo puts back
	if v, ok, err := b.store.VivoTierByName(ctx, name); err == nil && ok {
		was = &v
	}
	now := VivoTier{Name: name, Tier: tier, Note: note, UpdatedBy: mod, UpdatedAt: b.now()}
	created, err := b.store.SetVivoTier(ctx, now)
	if err != nil {
		log.Printf("tier set: %v", err)
		b.editReply(i, "Couldn't save that. Try again.")
		return
	}
	verb := "moved"
	if created {
		verb = "added"
	}
	line := fmt.Sprintf("%s %s **%s** to tier **%s** on the tier list (in %s).", mention(mod), verb, escapeName(name), escapeName(tier),
		b.serverLabel(g.GuildID))
	if !known {
		line += " (" + tierNotInGame + ")"
	}
	if note != "" {
		line += " Note: " + escapeName(note)
	}
	b.modAct(ctx, true, ModAction{Mod: mod, Guild: g.GuildID, Kind: ActTierSet, Target: name, Before: tierSnap(was), After: tierSnap(&now)}, line) // batch 57
	reply := fmt.Sprintf("Saved: %s is tier **%s**. See `/tierlist`.", VivoHead(name, roster), escapeName(tier))
	if !known { // batch 23: saved anyway, so a typo never blocks a mod
		reply = fmt.Sprintf("Saved: **%s** is tier **%s**. It's %s: check the spelling (`/mod tier-remove` takes it off).",
			escapeName(name), escapeName(tier), tierNotInGame)
	}
	b.editReply(i, reply)
}

// tierLabelChoices: the configured labels matching typed (autocomplete of /mod tier-set tier).
func (b *Bot) tierLabelChoices(typed string) []*discordgo.ApplicationCommandOptionChoice {
	typed = strings.ToLower(strings.TrimSpace(typed))
	var out []*discordgo.ApplicationCommandOptionChoice
	for _, l := range b.cfg().Tiers() {
		if typed == "" || strings.Contains(strings.ToLower(l), typed) {
			out = append(out, choice(l+" tier", l))
		}
	}
	return out
}

// vivoChoices: vivosaur names matching typed by their short or long name (names starting with it first): the names
// on the tier list (with their tier) and, with known, the whole roster and the vivosaur_names config list (batch 23).
// The value is always the stored (short) name.
func (b *Bot) vivoChoices(ctx context.Context, typed string, known bool) []*discordgo.ApplicationCommandOptionChoice {
	var rows []VivoTier
	if b.store != nil {
		var err error
		if rows, err = b.store.VivoTiers(ctx); err != nil {
			log.Printf("tier list autocomplete: %v", err)
		}
	}
	var names []string
	shown := map[string]string{}
	alt := map[string]string{}
	seen := map[string]bool{}
	add := func(n, tier string) {
		k := strings.ToLower(n)
		if n == "" || seen[k] {
			return
		}
		seen[k] = true
		names = append(names, n)
		label := n
		if v, ok := roster.Lookup(n); ok {
			if !strings.EqualFold(v.Long, v.Short) {
				label += " (" + v.Long + ")"
				alt[n] = v.Long
			}
			label += fmt.Sprintf(" · #%d", v.ID)
		}
		if tier != "" {
			label += " · " + tier + " tier"
		}
		if label != n {
			shown[n] = label
		}
	}
	for _, r := range rows {
		add(r.Name, r.Tier)
	}
	if known {
		for _, v := range roster.List {
			add(v.Short, "")
		}
		for _, n := range b.cfg().VivosaurNames {
			add(roster.Canonicalize(n), "")
		}
	}
	return VivoMatches(names, shown, alt, typed)
}

// VivoMatches: the names matching typed, ignoring case, by the name or its alt (the long name): prefix matches
// first, then the others containing it; at most 25; shown = a choice's label when it isn't the name itself.
func VivoMatches(names []string, shown, alt map[string]string, typed string) []*discordgo.ApplicationCommandOptionChoice {
	t := strings.ToLower(SanitizeVivoName(typed))
	var first, rest []*discordgo.ApplicationCommandOptionChoice
	for _, n := range names {
		l, a := strings.ToLower(n), strings.ToLower(alt[n])
		label := n
		if s, ok := shown[n]; ok {
			label = s
		}
		switch {
		case strings.HasPrefix(l, t) || (a != "" && strings.HasPrefix(a, t)):
			first = append(first, choice(label, n))
		case strings.Contains(l, t) || (a != "" && strings.Contains(a, t)):
			rest = append(rest, choice(label, n))
		}
	}
	out := append(first, rest...)
	if len(out) > 25 {
		out = out[:25]
	}
	return out
}
