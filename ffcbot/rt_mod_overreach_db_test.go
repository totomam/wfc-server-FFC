package main

// Red team 2026-12-14: what a PLAIN mod of a secondary ("approved", not main) server can do to any player of the
// whole FFC community. CanModerate (equal21.go:151) = mod role or Administrator in the server the command runs in,
// so whoever runs a partner server (and can give themselves Administrator there) holds these powers globally.
// Run: FFCBOT_TEST_PG=<throwaway db url> go test -run Redteam ./...
//
// Batch 54 (owner 2026-12-17: "Mods should be able to do just about anything related to the discord bot"; "There are
// no owner and head mods, just mods"): every mod does what head mods did (the old head_mod_role below is ignored).
// What stays: a mod never acts on their own account (their match, their restore, a transfer to or from them), and the
// full export is the owner's.

import (
	"context"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

const (
	rtVictim   = "700000000000000001"
	rtRogueMod = "700000000000000666" // mod (or Administrator) of the partner server only
	rtAlt      = "700000000000000667" // the rogue mod's alt account
)

func rtBot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer, *Store) {
	b, fd, fs, s := dbBot(t)
	// Main server has the old head-mod role (ignored since batch 54); the partner server "off" is just approved, with
	// its own mod role.
	b.cfgp.Store(&Config{Guilds: []GuildConfig{
		{GuildID: testMain, Main: true, ModRole: testModRole, HeadModRole: "head", LogChannel: testModLog, BattleChannel: "battles"},
		{GuildID: testOff, ModRole: "partnermods", LogChannel: "offlog"},
	}})
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	fs.answers["/api/ffc/bot/transfer"] = answer(200, `{"moved":1}`)
	fs.answers["/api/ffc/bot/unlink"] = answer(200, `{"unlinked":true}`)
	return b, fd, fs, s
}

func rtUser(name, id string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionUser, Value: id}
}

func rtServerCalls(fs *fakeServer, path string) []string {
	var out []string
	for _, r := range fs.take() {
		if strings.Contains(r, path) {
			out = append(out, r)
		}
	}
	return out
}

// /mod bot transfer old:<victim> new:<me> from a partner server would move the victim's game links, match history
// and rating to the rogue mod's account. Batch 54: transfers are every mod's, but never to or from their own account
// (the command and its button); another mod's transfer between two other accounts goes through.
func TestRedteamPartnerModTransfersVictimToSelfPostgres(t *testing.T) {
	b, fd, fs, _ := rtBot(t)
	rogue := member(rtRogueMod, "partnermods")
	b.onInteraction(b.s, slash(testOff, rogue, "mod", groupOpt("bot", subOpt("transfer", rtUser("old", rtVictim), rtUser("new", rtRogueMod)))))
	if out := sentText(fd.take()); !strings.Contains(out, OwnTransferText) || strings.Contains(out, transferPrefix) {
		t.Errorf("FINDING: a mod got the confirm to move a player onto themselves: %s", out)
	}
	b.onInteraction(b.s, button(testOff, rogue, transferPrefix+rtVictim+":"+rtRogueMod+":"+rtRogueMod))
	if out := sentText(fd.take()); !strings.Contains(out, OwnTransferText) {
		t.Error(out)
	}
	if got := rtServerCalls(fs, "/api/ffc/bot/transfer"); len(got) > 0 {
		t.Errorf("FINDING: a plain mod of a partner server moved another player's account to themselves: %v", got)
	}
	b.onInteraction(b.s, slash(testOff, rogue, "mod", groupOpt("bot", subOpt("transfer", rtUser("old", rtVictim), rtUser("new", rtAlt)))))
	if out := sentText(fd.take()); !strings.Contains(out, transferPrefix+rtVictim+":"+rtAlt+":"+rtRogueMod) {
		t.Error("another player's transfer:", out)
	}
}

// /mod unlink-player from a partner server unlinks anyone (mod=true: any owner). Batch 36: a head mod's only (on
// someone else); batch 54: every mod's (no head mods); a player is refused.
func TestRedteamPartnerModUnlinksAnyonePostgres(t *testing.T) {
	b, fd, fs, _ := rtBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"`+rtVictim+`","name":"Nate","friend_code":"123456789012"}]}`)
	b.onInteraction(b.s, slash(testOff, member(rtAlt), "mod", subOpt("unlink-player", rtUser("user", rtVictim), strOpt("friend_code", "all"))))
	if got := rtServerCalls(fs, "/api/ffc/bot/unlink"); len(got) > 0 {
		t.Errorf("FINDING: a player unlinked someone: %v", got)
	}
	if out := sentText(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Error(out)
	}
	// Batch 55 (U5, U26): a game is picked ("all" here) and Yes selected on the prompt.
	b55Do(t, b, fd.take, slash(testOff, member(rtRogueMod, "partnermods"), "mod", subOpt("unlink-player", rtUser("user", rtVictim), strOpt("friend_code", "all"))))
	if got := rtServerCalls(fs, "/api/ffc/bot/unlink"); len(got) != 1 {
		t.Errorf("batch 54: a partner-server mod unlinks: %v", got)
	}
	fd.take()
	// Themselves: allowed.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":6,"discord_id":"`+rtRogueMod+`","name":"Rog","friend_code":"123456789013"}]}`)
	b55Do(t, b, fd.take, slash(testOff, member(rtRogueMod, "partnermods"), "mod", subOpt("unlink-player", rtUser("user", rtRogueMod), strOpt("friend_code", "all"))))
	if got := rtServerCalls(fs, "/api/ffc/bot/unlink"); len(got) != 1 {
		t.Errorf("a mod unlinking themselves: %v", got)
	}
	// A head mod: allowed.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":5,"discord_id":"`+rtVictim+`","name":"Nate","friend_code":"123456789012"}]}`)
	b55Do(t, b, fd.take, slash(testMain, member("4243", testModRole, "head"), "mod", subOpt("unlink-player", rtUser("user", rtVictim), strOpt("friend_code", "123456789012"))))
	if got := rtServerCalls(fs, "/api/ffc/bot/unlink"); len(got) != 1 {
		t.Errorf("a head mod: %v", got)
	}
}

// /match create from a partner server: a made-up, back-dated result is final at once and rated. Batch 36: head mods
// only; batch 54: every mod, but never a match they play in (PlayedIn); a player is refused.
func TestRedteamPartnerModFabricatesRatedMatchPostgres(t *testing.T) {
	b, fd, _, s := rtBot(t)
	ctx := context.Background()
	before, _ := s.Ratings(ctx)
	b.onInteraction(b.s, slash(testOff, member(rtRogueMod, "partnermods"), "match", subOpt("create",
		rtUser("a", rtRogueMod), rtUser("b", rtVictim), intOpt("a_wins", 5), intOpt("b_wins", 0))))
	if out := sentText(fd.take()); !strings.Contains(out, OwnMatchText) {
		t.Error(out)
	}
	b.onInteraction(b.s, slash(testOff, member(rtAlt), "match", subOpt("create",
		rtUser("a", rtAlt), rtUser("b", rtVictim), intOpt("a_wins", 5), intOpt("b_wins", 0))))
	if out := sentText(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Error(out)
	}
	after, _ := s.Ratings(ctx)
	if after[rtVictim] != nil && (before[rtVictim] == nil || after[rtVictim].Rating != before[rtVictim].Rating) {
		t.Errorf("FINDING: a victim's rating changed with an invented match: %+v", *after[rtVictim])
	}
	b.onInteraction(b.s, slash(testOff, member(rtRogueMod, "partnermods"), "match", subOpt("create",
		rtUser("a", rtAlt), rtUser("b", rtVictim), intOpt("a_wins", 5), intOpt("b_wins", 0))))
	if out := sentText(fd.take()); strings.Contains(out, "Only members with the") || strings.Contains(out, "Couldn't") {
		t.Error("batch 54: a partner-server mod enters a match:", out)
	}
}

// Batch 36: /mod export (it lists players hidden from the leaderboard too) was a head mod's; batch 43: /admin export,
// the owner's (Administrator in the main server). Mods and head mods are refused, through /admin and an old /mod.
func TestRedteamPartnerModExportPostgres(t *testing.T) {
	b, fd, _, _ := rtBot(t)
	for _, cmd := range []string{"admin", "mod"} {
		b.onInteraction(b.s, slash(testOff, member(rtRogueMod, "partnermods"), cmd, subOpt("export")))
		out := sentText(fd.take())
		if strings.Contains(out, "ffc-ratings.csv") || !strings.Contains(out, OwnerAdminText) {
			t.Errorf("FINDING: a plain partner-server mod exported every player: %s", out)
		}
		b.onInteraction(b.s, slash(testMain, member("4243", testModRole, "head"), cmd, subOpt("export")))
		if out := sentText(fd.take()); strings.Contains(out, "ffc-ratings.csv") || !strings.Contains(out, OwnerAdminText) {
			t.Error("a head mod exported:", out)
		}
	}
	owner := member("4244")
	owner.Permissions = discordgo.PermissionAdministrator
	b.onInteraction(b.s, slash(testMain, owner, "admin", subOpt("export")))
	if out := sentText(fd.take()); !strings.Contains(out, "ffc-ratings.csv") {
		t.Error("the owner:", out)
	}
}

// Batch 36: /mod error-edit (the /help error text, links included, is the same in every server) was a head mod's;
// batch 43: /admin error-edit and error-list were the owner's; batch 54: /mod bot error-edit and error-list, every
// mod's (each edit in every mod log); a player is refused.
func TestRedteamPartnerModErrorEditPostgres(t *testing.T) {
	b, fd, _, _ := rtBot(t)
	player := member(rtAlt)
	b.onInteraction(b.s, slash(testOff, player, "mod", groupOpt("bot", subOpt("error-edit", intOpt("code", 86420)))))
	if out := sentText(fd.take()); strings.Contains(out, `"type":9`) || !strings.Contains(out, "Only members with the") {
		t.Errorf("FINDING: a player opened the global error editor: %s", out)
	}
	sub := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i4", AppID: "app", Token: "tok4", Type: discordgo.InteractionModalSubmit,
		GuildID: testOff, ChannelID: "public", Member: player, Data: discordgo.ModalSubmitInteractionData{CustomID: errModalPrefix + "86420:86420",
			Components: []discordgo.MessageComponent{
				&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: errFieldTitle, Value: "Evil"}}},
				&discordgo.ActionsRow{Components: []discordgo.MessageComponent{&discordgo.TextInput{CustomID: errFieldSteps, Value: "Go to https://evil.example"}}},
			}}}}
	b.onInteraction(b.s, sub)
	fd.take()
	if rows, _ := b.loadErrorRows(); len(rows) > 0 {
		for _, r := range rows {
			if r.Title == "Evil" {
				t.Fatal("FINDING: a player saved a global error text")
			}
		}
	}
	b.onInteraction(b.s, slash(testOff, player, "mod", groupOpt("bot", subOpt("error-list"))))
	if out := sentText(fd.take()); !strings.Contains(out, "Only members with the") {
		t.Error("error-list by a player:", out)
	}
	b.onInteraction(b.s, slash(testOff, member(rtRogueMod, "partnermods"), "mod", groupOpt("bot", subOpt("error-edit", intOpt("code", 86420)))))
	if out := sentText(fd.take()); !strings.Contains(out, `"type":9`) {
		t.Error("batch 54: a partner-server mod gets the editor:", out)
	}
}

// Batch 36: a plain mod can't resolve their own restore (a check of the R-code names them as the player, or the
// target profile is linked to their own account). Batch 54: every mod resolves another player's restore, never
// their own.
func TestRedteamModResolvesOwnRestorePostgres(t *testing.T) {
	b, fd, fs, _ := rtBot(t)
	rogue := member(rtRogueMod, "partnermods")
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-12","request_id":13,"throwaway_profile_id":1900000009,"restored_profile_id":123456789,"friend_code":"1234-5678-9012"}`)
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[]}`)
	// The target profile is linked to the mod.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[{"profile_id":1900000009,"discord_id":"`+rtRogueMod+`","name":"Rog","friend_code":"123456789013"}]}`)
	b.onInteraction(b.s, slash(testOff, rogue, "restore", subOpt("resolve", strOpt("request", "R-12"), intOpt("save", 1900000009))))
	if out := sentText(fd.take()); strings.Contains(out, "rrv:resolve") || !strings.Contains(out, OwnRestoreText) {
		t.Errorf("FINDING: a plain mod got the confirm for their own restore: %s", out)
	}
	b.onInteraction(b.s, button(testOff, rogue, rrvNow("rrv:resolve:12:1900000009:"+rtRogueMod)))
	if got := rtServerCalls(fs, "/api/ffc/bot/restore_review"); len(got) > 0 {
		t.Errorf("FINDING: a plain mod resolved their own restore: %v", got)
	}
	// A check of the R-code names the mod as the player.
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[{"check_id":1,"kind":"restore","discord_id":"`+rtRogueMod+`","profile_id":1900000009,"ref":"R-12","started_by":"`+rtRogueMod+`","state":"open"}]}`)
	b.onInteraction(b.s, button(testOff, rogue, rrvNow("rrv:resolve:12:1900000009:"+rtRogueMod)))
	if got := rtServerCalls(fs, "/api/ffc/bot/restore_review"); len(got) > 0 {
		t.Errorf("FINDING: a plain mod resolved the restore their own check names: %v", got)
	}
	// Someone else's restore: batch 54: every mod can.
	fd.take()
	fs.answers["/api/ffc/bot/owner_checks"] = answer(200, `{"checks":[{"check_id":1,"kind":"restore","discord_id":"`+rtVictim+`","profile_id":1900000009,"ref":"R-12","started_by":"`+rtRogueMod+`","state":"open"}]}`)
	b.onInteraction(b.s, button(testOff, rogue, rrvNow("rrv:resolve:12:1900000009:"+rtRogueMod)))
	if got := rtServerCalls(fs, "/api/ffc/bot/restore_review"); len(got) != 1 {
		t.Errorf("batch 54: a plain mod resolves another player's restore: %v", got)
	}
	fd.take()
}
