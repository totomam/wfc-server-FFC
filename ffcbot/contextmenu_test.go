package main

import (
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 17b: the context menus answer privately, through onInteraction, without reading chat on their own.

func menu(guild string, m *discordgo.Member, name string, typ discordgo.ApplicationCommandType, target string,
	resolved *discordgo.ApplicationCommandInteractionDataResolved) *discordgo.InteractionCreate {
	i := slash(guild, m, name)
	i.Data = discordgo.ApplicationCommandInteractionData{Name: name, CommandType: typ, TargetID: target, Resolved: resolved}
	return i
}

func TestExplainErrorMenu(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	msg := &discordgo.Message{ID: "m9", Content: "help, my DS says error 86420 and sometimes 20110"}
	b.onInteraction(b.s, menu(testMain, member("1"), ExplainErrorMenu, discordgo.MessageApplicationCommand, "m9",
		&discordgo.ApplicationCommandInteractionDataResolved{Messages: map[string]*discordgo.Message{"m9": msg}}))
	calls := fd.take()
	checkPrivate(t, calls)
	out := sentText(calls)
	if !strings.Contains(out, "Error 86420") || !strings.Contains(out, "Error 20110") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, menu(testMain, member("1"), ExplainErrorMenu, discordgo.MessageApplicationCommand, "m8",
		&discordgo.ApplicationCommandInteractionDataResolved{Messages: map[string]*discordgo.Message{"m8": {ID: "m8", Content: "gg 3-2"}}}))
	calls = fd.take()
	checkPrivate(t, calls)
	if !strings.Contains(sentText(calls), "No error code in that message") || !strings.Contains(sentText(calls), `"ux:ec"`) {
		t.Fatal(sentText(calls))
	}
	if len(contextMenus17b) != 2 || contextMenus17b[0].Type != discordgo.UserApplicationCommand || contextMenus17b[1].Type != discordgo.MessageApplicationCommand {
		t.Fatal("menus")
	}
}
