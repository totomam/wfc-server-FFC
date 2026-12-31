package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Batch 18: /setup create_channels, the parts that need no database (plan, overwrites, permissions, preview).

func planNames(p ChannelPlan) []string {
	var out []string
	for _, c := range p.Create {
		out = append(out, c.Name)
	}
	return out
}

func planKeys(p ChannelPlan, name string) []string {
	for _, c := range p.Create {
		if c.Name == name {
			return c.Keys
		}
	}
	return nil
}

// Batch 29: three channels (#start-here, #battles, #mod) instead of nine, the same in every server.
func TestPlanChannelsEverywhere(t *testing.T) {
	p := PlanChannels(map[string]string{})
	if got, want := planNames(p), []string{"start-here", "battles", "mod"}; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if k := planKeys(p, "start-here"); !reflect.DeepEqual(k, []string{"panel"}) {
		t.Fatal(k)
	}
	if k := planKeys(p, "battles"); !reflect.DeepEqual(k, []string{"battle_channel", "links_channel", "leaderboard_channel", "tournament_channel", "lfb_channel"}) {
		t.Fatal(k)
	}
	if k := planKeys(p, "mod"); !reflect.DeepEqual(k, []string{"modqueue_channel", "log_channel", "mod_dashboard"}) {
		t.Fatal(k)
	}
	for _, c := range p.Create {
		if c.Mod != (c.Name == "mod") {
			t.Fatal("privacy", c)
		}
	}
	for _, s := range createSlots {
		if s.Key == "status_channel" || s.Key == "leaderboard_live" {
			t.Fatal("the status embed and the live leaderboard are optional now:", s.Key)
		}
	}
}

// Only unset settings get a channel; a set one is kept, and the others of its group share it.
func TestPlanChannelsOnlyUnset(t *testing.T) {
	p := PlanChannels(map[string]string{"battle_channel": "B", "log_channel": "LOG"})
	if got, want := planNames(p), []string{"start-here", "mod"}; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(p.Reuse, []ChannelAssign{{"links_channel", "B"}, {"leaderboard_channel", "B"}, {"tournament_channel", "B"}, {"lfb_channel", "B"}}) {
		t.Fatal(p.Reuse)
	}
	if k := planKeys(p, "mod"); !reflect.DeepEqual(k, []string{"modqueue_channel", "mod_dashboard"}) {
		t.Fatal(k)
	}
	if len(p.Kept) != 2 {
		t.Fatal(p.Kept)
	}
	all := map[string]string{}
	for _, s := range createSlots {
		all[s.Key] = "x"
	}
	if p := PlanChannels(all); !p.Empty() {
		t.Fatal(p)
	}
}

func overwriteOf(os []*discordgo.PermissionOverwrite, id string) *discordgo.PermissionOverwrite {
	for _, o := range os {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// Public channels are read-only for @everyone (view inherited, no messages or threads), the bot can post; mod-only
// channels hide from @everyone and open to the mod role and the bot.
func TestChannelOverwrites(t *testing.T) {
	const basic = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks | discordgo.PermissionReadMessageHistory
	pub := ChannelOverwrites("start-here", false, "G", "BOT", "MOD", true, basic)
	if len(pub) != 2 {
		t.Fatal(pub)
	}
	ev := overwriteOf(pub, "G")
	if ev.Type != discordgo.PermissionOverwriteTypeRole || ev.Allow != 0 || ev.Deny&discordgo.PermissionSendMessages == 0 ||
		ev.Deny&discordgo.PermissionViewChannel != 0 || ev.Deny&(discordgo.PermissionCreatePublicThreads|discordgo.PermissionCreatePrivateThreads) == 0 {
		t.Fatalf("@everyone %+v", ev)
	}
	bot := overwriteOf(pub, "BOT")
	if bot.Type != discordgo.PermissionOverwriteTypeMember || bot.Deny != 0 || bot.Allow&basic != basic ||
		bot.Allow&discordgo.PermissionManageMessages != 0 || bot.Allow&discordgo.PermissionMentionEveryone != 0 {
		t.Fatalf("bot %+v", bot)
	}
	if overwriteOf(pub, "MOD") != nil {
		t.Fatal("mod role in a public channel")
	}
	// Pins when the bot may; threads and the role ping (only where it pings) in #battles.
	if o := overwriteOf(ChannelOverwrites("start-here", false, "G", "BOT", "", false, basic|discordgo.PermissionManageMessages), "BOT"); o.Allow&discordgo.PermissionManageMessages == 0 {
		t.Fatal(o)
	}
	trn := ChannelOverwrites("battles", false, "G", "BOT", "", false, basic)
	if o := overwriteOf(trn, "BOT"); o.Allow&(discordgo.PermissionCreatePrivateThreads|discordgo.PermissionSendMessagesInThreads) !=
		discordgo.PermissionCreatePrivateThreads|discordgo.PermissionSendMessagesInThreads {
		t.Fatal(o)
	}
	if o := overwriteOf(trn, "G"); o.Deny&discordgo.PermissionSendMessagesInThreads != 0 {
		t.Fatal("players must be able to write in their set threads", o)
	}
	if o := overwriteOf(ChannelOverwrites("battles", false, "G", "BOT", "", true, basic), "BOT"); o.Allow&discordgo.PermissionMentionEveryone == 0 {
		t.Fatal(o)
	}
	if o := overwriteOf(ChannelOverwrites("battles", false, "G", "BOT", "", false, basic), "BOT"); o.Allow&discordgo.PermissionMentionEveryone != 0 {
		t.Fatal(o)
	}
	mod := ChannelOverwrites("mod", true, "G", "BOT", "MOD", true, basic)
	if len(mod) != 3 {
		t.Fatal(mod)
	}
	if o := overwriteOf(mod, "G"); o.Deny != discordgo.PermissionViewChannel || o.Allow != 0 {
		t.Fatalf("@everyone %+v", o)
	}
	if o := overwriteOf(mod, "MOD"); o.Type != discordgo.PermissionOverwriteTypeRole || o.Allow&(discordgo.PermissionViewChannel|discordgo.PermissionSendMessages) !=
		discordgo.PermissionViewChannel|discordgo.PermissionSendMessages || o.Deny != 0 {
		t.Fatalf("mod %+v", o)
	}
	if o := overwriteOf(mod, "BOT"); o.Allow&discordgo.PermissionViewChannel == 0 {
		t.Fatalf("bot %+v", o)
	}
	// No mod role: admins only (they see it through their own permissions), the bot still can.
	if nm := ChannelOverwrites("mod", true, "G", "BOT", "", true, basic); len(nm) != 2 || overwriteOf(nm, "BOT") == nil {
		t.Fatal(nm)
	}
}

// What the bot must have: Manage Channels, Manage Roles and every bit it sets in an overwrite.
func TestMissingCreatePerms(t *testing.T) {
	main := PlanChannels(map[string]string{})
	all := int64(discordgo.PermissionManageChannels | discordgo.PermissionManageRoles | discordgo.PermissionViewChannel |
		discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks | discordgo.PermissionReadMessageHistory |
		discordgo.PermissionCreatePublicThreads | discordgo.PermissionCreatePrivateThreads | discordgo.PermissionSendMessagesInThreads |
		discordgo.PermissionMentionEveryone)
	if m := MissingCreatePerms(main, all, "G", "BOT", "MOD", true); m != nil {
		t.Fatal(m)
	}
	if m := MissingCreatePerms(main, discordgo.PermissionAdministrator, "G", "BOT", "", true); m != nil {
		t.Fatal("administrator", m)
	}
	m := MissingCreatePerms(main, all&^(discordgo.PermissionManageRoles|discordgo.PermissionMentionEveryone), "G", "BOT", "MOD", true)
	if !reflect.DeepEqual(m, []string{"Manage Roles", "Mention @everyone, @here, and All Roles"}) {
		t.Fatal(m)
	}
	// A server whose board doesn't ping (lfb.pings false): no Mention All Roles needed.
	if m := MissingCreatePerms(PlanChannels(nil), all&^discordgo.PermissionMentionEveryone, "G", "BOT", "", false); m != nil {
		t.Fatal(m)
	}
	if m := MissingCreatePerms(main, 0, "G", "BOT", "", true); len(m) < 2 || m[0] != "Manage Channels" || m[1] != "Manage Roles" {
		t.Fatal(m)
	}
	if txt := MissingPermsText([]string{"Manage Channels"}); !strings.Contains(txt, "**Manage Channels**") || !strings.Contains(txt, "Nothing was created") {
		t.Fatal(txt)
	}
}

// The preview lists only what is missing, what stays, and says when no mod role is set.
func TestCreatePreviewText(t *testing.T) {
	p := PlanChannels(map[string]string{"battle_channel": "B", "log_channel": "LOG"})
	txt := CreatePreviewText(p, "", false, true)
	for _, want := range []string{"a new category **FFC BOT**", "#start-here: Get-started panel with the live status", "#mod: notes for mods, mod dashboard",
		"link announcements: uses the existing <#B>", "looking-for-battle board: uses the existing <#B>", "battle reports <#B>", "mod log <#LOG>",
		"No mod role is set", "only admins", "15 minutes"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("%q missing:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "#battles:") {
		t.Fatalf("#battles listed:\n%s", txt)
	}
	txt = CreatePreviewText(PlanChannels(nil), "MOD", true, true)
	if !strings.Contains(txt, "the existing category") || !strings.Contains(txt, "<@&MOD>") || strings.Contains(txt, "No mod role") ||
		!strings.Contains(txt, "#battles: battle reports, link announcements") || !strings.Contains(txt, "Battle pings") {
		t.Fatal(txt)
	}
	if strings.Contains(CreatePreviewText(PlanChannels(nil), "MOD", true, false), "Battle pings") {
		t.Fatal("pings")
	}
}

// /help For mods names the command and still fits a message.
func TestHelpModsCreateChannels(t *testing.T) {
	h := HelpTopic(nil, HelpMods)
	if !strings.Contains(h, "`/mod setup`") || len([]rune(h)) > 1900 { // batch 54: setup is /mod's again
		t.Fatal(len([]rune(h)), h)
	}
}
