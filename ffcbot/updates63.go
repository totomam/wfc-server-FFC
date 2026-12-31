package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 63 (owner @totomam, 2026-12-17: "I've made an updates channel ... Please keep an updated feature list there.
// This list needs to be clear, easy to read, and concise"): the bot keeps ONE feature-list post in each server's
// updates_channel (config, per server). It is posted silently once and then edited in place whenever FeatureListText
// changes (ops updates the text with each release), and posted again if someone deletes it.

// battleBotText: the game server's computer opponent, by friend code of each version of the game.
const battleBotText = "Battle the computer: add " + battleBotCodes + " as a friend and host a friend battle. It never counts for your rating."

// FeatureListText: the feature list (owner 2026-12-17: "more human"; ops keeps it current; no emoji). Shown as the
// card's text, so up to 4096 characters.
const FeatureListText = `Here is everything the FFC BOT can do. This post stays up to date as new things are added.

**Getting started**
• Connect the game to our server once: ` + "`" + `/help` + "`" + ` → **Connection help**.
• Then link your game with ` + "`" + `/link` + "`" + ` (or **Link my game** on the panel). Add the code it gives you in-game, go online, and you're set.
• Lost your friend code on a new save? The restore page (` + "`" + `/help error:60000` + "`" + `) gets your old one back.

**Playing**
• Battles between linked players post by themselves. After some minutes the post shows the score the game server saw: select **That's right**, or **Report score** if it's wrong.
• Looking for someone to play? Hop on the **Looking for a battle** board for 30 minutes to 2 hours, or turn on battle pings.
• Want a specific opponent? Hold their name, then **Apps → Challenge to a battle** (they must be on the board or have battle pings on).
• Nobody around? ` + battleBotText + ` Or search in **Battle with Anyone**.
• Friend has the Japanese game? ` + "`" + `/crosscode` + "`" + ` gives you the code they need.
• Forgot to report? **My matches** shows anything still waiting on you, and the bot pings you once if your opponent already answered.

**Your stats**
• ` + "`" + `/profile` + "`" + ` shows your rating, record, level and badges. Add a player to see your head-to-head.
• ` + "`" + `/leaderboard` + "`" + ` has a combined board and one for every tier.
• Earn levels and badges as you play, and climb each season.
• A weekly post shows the top players, the biggest upsets and new badges.

**Tournaments**
• Sign up right from the tournament post. Double elimination, Swiss and round robin, with a tier limit if the mods want one.
• **My next set** tells you who you play and by when.
• Turn on the **Tournament news** role to hear when sign-ups open.

**Help and info**
• ` + "`" + `/help` + "`" + ` explains everything, including how to connect.
• Got an error code? ` + "`" + `/help error` + "`" + `, or hold the message → **Apps → Explain FFC error**.
• ` + "`" + `/vivo` + "`" + ` for any vivosaur's stats and skills, and ` + "`" + `/tierlist` + "`" + ` for the community tier list.
• ` + "`" + `/code` + "`" + ` shares your friend code.
• ` + "`" + `/settings` + "`" + ` lets you hide from leaderboards, pick your home server, unlink a game or delete your data.

**Fair play**
• Rating limits per opponent and checks for second accounts keep the leaderboard honest.
• The bot never DMs you.

**For mods**
• Everything that needs you shows up on the **Mod dashboard** post in #mod, with a **How to mod** guide.
• Fix or cancel matches with buttons, and undo most actions for 24 hours.
• Look up a player: hold their name → **Apps → ` + LookupMenuName + `**.
• Run tournaments, handle friend-code restores, edit the tier list, and manage the bot with ` + "`" + `/mod bot` + "`" + ` and ` + "`" + `/mod setup` + "`" + `.`

// FeatureListTitle: the card's title.
const FeatureListTitle = "What FFC BOT can do"

// updatesEvery: how often the post is checked (a deleted post comes back within this time).
const updatesEvery = 30 * time.Minute

func featureListHash(text string) string {
	h := sha256.Sum256([]byte(FeatureListTitle + "\x00" + text))
	return hex.EncodeToString(h[:8])
}

// updatesTick keeps the feature-list post of every server with an updates channel.
func (b *Bot) updatesTick() {
	if b.store == nil || b.s == nil {
		return
	}
	for _, g := range b.guildList() {
		if g.UpdatesChannel == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		b.syncUpdatesPost(ctx, g.GuildID, g.UpdatesChannel)
		cancel()
	}
}

// syncUpdatesPost edits the stored post when the text changed (or re-checks it exists), else posts it again.
func (b *Bot) syncUpdatesPost(ctx context.Context, guild, channel string) {
	idKey, hashKey := "updates_msg:"+guild, "updates_hash:"+guild
	id, err := b.store.Meta(ctx, idKey)
	if err != nil {
		return // a read error: try again next round, never post twice
	}
	hash, err := b.store.Meta(ctx, hashKey)
	if err != nil {
		return
	}
	text := FeatureList(b.cfg().RatingModes)
	want := featureListHash(text)
	if id != "" && strings.HasPrefix(id, channel+"/") {
		msgID := strings.TrimPrefix(id, channel+"/")
		if hash == want {
			if _, err := b.s.ChannelMessage(channel, msgID); err == nil || !isUnknownMessage(err) {
				return // still there (or a passing error)
			}
		} else {
			empty, embeds := "", []*discordgo.MessageEmbed{featureListEmbed(text)}
			if _, err := b.s.ChannelMessageEditComplex(&discordgo.MessageEdit{ID: msgID, Channel: channel, Content: &empty,
				Embeds: &embeds, AllowedMentions: noMentions()}); err == nil {
				_ = b.store.SetMeta(ctx, hashKey, want)
				log.Printf("feature list updated in %s", guild)
				return
			} else if !isUnknownMessage(err) {
				log.Printf("feature list edit in %s: %v", guild, err)
				return
			}
		}
	}
	m, err := b.s.ChannelMessageSendComplex(channel, silent(&discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{featureListEmbed(text)},
		AllowedMentions: noMentions()}))
	if err != nil {
		log.Printf("feature list post in %s: %v", guild, err)
		return
	}
	if err := b.store.SetMeta(ctx, idKey, channel+"/"+m.ID); err != nil {
		log.Printf("feature list id save in %s: %v", guild, err)
	}
	_ = b.store.SetMeta(ctx, hashKey, want)
	log.Printf("feature list posted in %s", guild)
}

// featureListEmbed: the card.
func featureListEmbed(text string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: FeatureListTitle, Description: text, Color: resultCardColor}
}

// isUnknownMessage: Discord says the message (or channel) is gone.
func isUnknownMessage(err error) bool {
	var re *discordgo.RESTError
	if e, ok := err.(*discordgo.RESTError); ok {
		re = e
	}
	if re == nil || re.Message == nil {
		return false
	}
	return re.Message.Code == discordgo.ErrCodeUnknownMessage || re.Message.Code == discordgo.ErrCodeUnknownChannel
}
