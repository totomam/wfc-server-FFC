package main

import (
	"context"
	"fmt"

	"github.com/bwmarrin/discordgo"
)

// The presses on the create card and the tournament card that the tests of a running tournament need.

// tConf: a create card's settings, without a time limit.
func tConf(name, format string, bestOf int, more ...func(*TConfSnap)) TConfSnap {
	c := DefaultConf(name)
	c.Format, c.BestOf, c.RoundHours = format, bestOf, 0
	for _, f := range more {
		f(&c)
	}
	return c
}

// tCreate: [Create] on a card with c.
func tCreate(b *Bot, guild string, m *discordgo.Member, c TConfSnap) *discordgo.InteractionCreate {
	key := b.b59.add(tDraft{Mod: m.User.ID, Guild: guild, Conf: c}, b.now())
	return button(guild, m, draftID("dc", key, m.User.ID))
}

// tPress: a button of the server's current tournament's card: "st" Start…, "cx" Cancel tournament…
func tPress(b *Bot, guild string, m *discordgo.Member, kind string) *discordgo.InteractionCreate {
	t, _ := b.store.ActiveTournament(context.Background(), guild)
	if t == nil {
		t = &Tournament{ID: 999999}
	}
	return button(guild, m, tid59(kind, t.ID, m.User.ID))
}

// tRemove: player picked in Remove a player….
func tRemove(b *Bot, guild string, m *discordgo.Member, player string) *discordgo.InteractionCreate {
	i := tPress(b, guild, m, "fp")
	return selectMenu(guild, m, i.MessageComponentData().CustomID, false, player)
}

// tScore: Yes to a score for set n (from 1) of the newest tournament.
func tScore(b *Bot, guild string, m *discordgo.Member, n, aw, bw int) *discordgo.InteractionCreate {
	t, _ := b.store.LatestTournament(context.Background(), guild)
	return button(guild, m, fmt.Sprintf("%ssy:%d:%d:%d:%d:%s", b59Prefix, t.ID, n-1, aw, bw, m.User.ID))
}
