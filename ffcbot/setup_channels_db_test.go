package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 18: /setup create_channels end to end, against the throwaway Postgres (FFCBOT_TEST_PG), a fake game server
// and a fake Discord that knows the bot's roles and creates channels.

// fakeGuild18: a fake Discord for create_channels. The bot ("app") holds botrole with perms; channels lists the
// server's channels; a channel whose name is in fail is refused (403).
type fakeGuild18 struct {
	*fakeDiscord
	mu       sync.Mutex
	perms    int64
	channels string
	fail     map[string]bool
	next     int
	created  []createdChannel18
}

type createdChannel18 struct {
	ID, Name, Parent string
	Type             int
	Overwrites       []*discordgo.PermissionOverwrite
}

func (f *fakeGuild18) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	f.fakeDiscord.mu.Lock()
	f.fakeDiscord.calls = append(f.fakeDiscord.calls, discordCall{r.Method, r.URL.Path, string(body)})
	f.fakeDiscord.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v9")
	reply := func(code int, out string) (*http.Response, error) {
		return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(out)), Request: r}, nil
	}
	parts := strings.Split(path, "/")
	switch {
	case r.Method == "GET" && len(parts) == 5 && parts[1] == "guilds" && parts[3] == "members" && parts[4] == "app":
		return reply(200, `{"user":{"id":"app"},"roles":["botrole"]}`)
	case r.Method == "GET" && len(parts) == 4 && parts[1] == "guilds" && parts[3] == "roles":
		return reply(200, fmt.Sprintf(`[{"id":"%s","name":"@everyone","permissions":"0"},{"id":"botrole","name":"FFC BOT","permissions":"%d"}]`, parts[2], f.perms))
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "guilds" && parts[3] == "roles":
		return reply(200, `{"id":"pingrole","name":"Battle pings"}`)
	case r.Method == "GET" && len(parts) == 4 && parts[1] == "guilds" && parts[3] == "channels":
		if f.channels == "" {
			return reply(200, `[]`)
		}
		var chs []*discordgo.Channel
		_ = json.Unmarshal([]byte(f.channels), &chs)
		for _, c := range f.created {
			if !slices.ContainsFunc(chs, func(o *discordgo.Channel) bool { return o.ID == c.ID }) {
				chs = append(chs, &discordgo.Channel{ID: c.ID, Name: c.Name, Type: discordgo.ChannelType(c.Type), ParentID: c.Parent, PermissionOverwrites: c.Overwrites})
			}
		}
		out, _ := json.Marshal(chs)
		return reply(200, string(out))
	case r.Method == "POST" && len(parts) == 4 && parts[1] == "guilds" && parts[3] == "channels":
		var d struct {
			Name       string                           `json:"name"`
			Type       int                              `json:"type"`
			Parent     string                           `json:"parent_id"`
			Overwrites []*discordgo.PermissionOverwrite `json:"permission_overwrites"`
		}
		_ = json.Unmarshal(body, &d)
		if f.fail[d.Name] {
			return reply(403, `{"message":"Missing Permissions","code":50013}`)
		}
		f.next++
		id := fmt.Sprintf("new%d", f.next)
		f.created = append(f.created, createdChannel18{ID: id, Name: d.Name, Parent: d.Parent, Type: d.Type, Overwrites: d.Overwrites})
		return reply(200, fmt.Sprintf(`{"id":"%s","name":"%s","type":%d}`, id, d.Name, d.Type))
	case r.Method == "POST" && strings.HasSuffix(path, "/messages"):
		f.next++
		return reply(200, fmt.Sprintf(`{"id":"m%d","channel_id":"%s"}`, f.next, parts[2]))
	}
	return reply(200, `{"id":"1","channel_id":"c"}`)
}

func (f *fakeGuild18) made() []createdChannel18 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]createdChannel18(nil), f.created...)
}

func (f *fakeGuild18) byName(name string) *createdChannel18 {
	for _, c := range f.made() {
		if c.Name == name {
			c := c
			return &c
		}
	}
	return nil
}

// allCreatePerms: what the bot needs for every channel of the main server.
const allCreatePerms = discordgo.PermissionManageChannels | discordgo.PermissionManageRoles | discordgo.PermissionViewChannel |
	discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks | discordgo.PermissionReadMessageHistory |
	discordgo.PermissionCreatePublicThreads | discordgo.PermissionCreatePrivateThreads | discordgo.PermissionSendMessagesInThreads |
	discordgo.PermissionMentionEveryone | discordgo.PermissionManageMessages

func bot18(t *testing.T) (*Bot, *fakeGuild18, *fakeServer, *Store) {
	t.Helper()
	b, _, fs, s := dbBot(t)
	ctx := context.Background()
	for _, tb := range tables17b {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	fg := &fakeGuild18{fakeDiscord: &fakeDiscord{}, perms: allCreatePerms, fail: map[string]bool{}}
	b.s.Client = &http.Client{Transport: fg}
	b.b17.sync = true
	b.noPace = true
	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	fs.answers["/api/ffc/bot/status"] = answer(200, `{"online":3,"battling":1}`)
	t.Cleanup(func() { // the status poll and the dashboard refresh /setup starts in the background
		b.status.mu.Lock()
		b.status.mu.Unlock()
		b.dash.run.Lock()
		b.dash.run.Unlock()
	})
	return b, fg, fs, s
}

func boolOpt18(name string, v bool) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionBoolean, Value: v}
}

var cchID = regexp.MustCompile(`cch:(go|no):[0-9]+:[0-9]+`)

// preview18 runs /setup create_channels:True and returns the answer and the Create button's id.
func preview18(t *testing.T, b *Bot, fg *fakeGuild18, guild string, m *discordgo.Member) (string, string) {
	t.Helper()
	b.onInteraction(b.s, slash(guild, m, "setup", boolOpt18("create_channels", true)))
	calls := fg.take()
	noDMs(t, calls)
	if !deferKind(t, calls) {
		t.Fatal("preview not private", sentText(calls))
	}
	if n := countCalls(calls, "POST", "/guilds/"+guild+"/channels"); n != 0 {
		t.Fatal("created before Create", sentText(calls))
	}
	goID, out := "", ""
	for _, c := range callsTo(calls, "PATCH", "/webhooks/app/tok/messages/@original") {
		var m struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(c.Body), &m); err != nil {
			t.Fatal(err)
		}
		out += m.Content + "\n"
	}
	for _, id := range cchID.FindAllString(sentText(calls), -1) {
		if strings.HasPrefix(id, "cch:go:") {
			goID = id
		}
	}
	return out, goID
}

func waitMeta18(t *testing.T, s *Store, key string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if v, _ := s.Meta(context.Background(), key); v != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never set:", key)
		}
	}
}

// Batch 29: the main server already has a battle channel and a mod log; the plan creates #start-here and #mod, the
// battle settings share the battle channel, only the asking admin can confirm, the settings are assigned through
// /mod setup's own code, the panel and the dashboard posted, one mod-log line, no pings.
func TestCreateChannelsMainPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	ctx := context.Background()
	if err := s.SetMeta(ctx, "lfb_channel:"+testMain, "oldlfb"); err != nil { // already set: left alone
		t.Fatal(err)
	}
	out, goID := preview18(t, b, fg, testMain, admin("9"))
	for _, want := range []string{"#start-here: Get-started panel with the live status", "#mod: notes for mods, mod dashboard",
		"link announcements: uses the existing <#battles>", "tournaments and set threads: uses the existing <#battles>", "a new category", "<@&mods>",
		"battle reports <#battles>", "mod log <#modlog>", "<#oldlfb>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("%q missing: %s", want, out)
		}
	}
	for _, not := range []string{"#battles:", "#status", "live leaderboard", "No mod role"} {
		if strings.Contains(out, not) {
			t.Fatalf("%q in the preview: %s", not, out)
		}
	}
	if goID == "" || !strings.Contains(goID, ":9:") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, admin("8"), goID))
	if out := sentText(fg.take()); !strings.Contains(out, "isn't yours") || strings.Contains(out, "/channels ") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, member("9"), goID))
	if out := sentText(fg.take()); !strings.Contains(out, "Only mods") { // batch 54: a player (every mod may)
		t.Fatal(out)
	}
	if len(fg.made()) != 0 {
		t.Fatal(fg.made())
	}

	b.onInteraction(b.s, button(testMain, admin("9"), goID))
	calls := fg.take()
	noDMs(t, calls)
	var names []string
	for _, c := range fg.made() {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "FFC BOT,start-here,mod" {
		t.Fatal(names)
	}
	cat, start, mod := fg.byName("FFC BOT"), fg.byName("start-here"), fg.byName("mod")
	if cat.Type != int(discordgo.ChannelTypeGuildCategory) || start.Parent != cat.ID || mod.Parent != cat.ID {
		t.Fatal(cat, start, mod)
	}
	ev, bot := overwriteOf(start.Overwrites, testMain), overwriteOf(start.Overwrites, "app")
	if ev == nil || ev.Deny&discordgo.PermissionSendMessages == 0 || ev.Deny&discordgo.PermissionViewChannel != 0 || bot == nil || len(start.Overwrites) != 2 {
		t.Fatal(start.Overwrites)
	}
	if ev, m := overwriteOf(mod.Overwrites, testMain), overwriteOf(mod.Overwrites, testModRole); ev == nil || ev.Deny != discordgo.PermissionViewChannel ||
		m == nil || m.Allow&discordgo.PermissionViewChannel == 0 {
		t.Fatal(mod.Overwrites)
	}
	g := b.guild(testMain)
	if g.BattleChannel != "battles" || g.LinksChannel != "battles" || g.LeaderboardChannel != "battles" || g.TournamentChannel != "battles" ||
		g.ModQueueChannel != mod.ID || g.LogChannel != "modlog" || g.ModRole != testModRole {
		t.Fatalf("%+v", g)
	}
	for key, want := range map[string]string{metaPanelChannel + testMain: start.ID, "dashboard_channel:" + testMain: mod.ID,
		"lfb_channel:" + testMain: "oldlfb", "status_channel:" + testMain: "", metaLiveChannel + testMain: ""} {
		if v, _ := s.Meta(ctx, key); v != want {
			t.Fatalf("%s = %q, want %q", key, v, want)
		}
	}
	if countCalls(calls, "POST", "/channels/"+start.ID+"/messages") != 1 || countCalls(calls, "PUT", "/channels/"+start.ID+"/pins/") != 0 {
		t.Fatal("panel", sentText(calls))
	}
	if p := callsTo(calls, "POST", "/channels/"+start.ID+"/messages"); !strings.Contains(p[0].Body, "p:lb") || !strings.Contains(p[0].Body, "Leaderboard") {
		t.Fatal("panel without the Leaderboard button", p[0].Body)
	}
	waitMeta18(t, s, "dashboard_msg:"+testMain)
	logs := 0
	for _, c := range callsTo(calls, "POST", "/channels/modlog/messages") {
		if strings.Contains(c.Body, "create_channels") {
			logs++
		}
	}
	if logs != 1 { // batch 54: a mod action, one mod-log line (batch 43: the journal)
		t.Fatal("mod log", sentText(calls))
	}
	for _, c := range calls {
		if c.Method == "POST" && strings.HasSuffix(c.Path, "/messages") {
			if parse, users, roles, ok := allowed(t, c.Body); ok && (len(parse) > 0 || len(users) > 0 || len(roles) > 0) {
				t.Fatal("ping:", c)
			}
		}
	}
	final := sentText(callsTo(calls, "PATCH", "/webhooks/app/tok2/messages/@original"))
	if !strings.Contains(final, "Created 2 channels") || !strings.Contains(final, "FFC BOT settings for this server") ||
		!strings.Contains(final, `"components":[]`) {
		t.Fatal(final)
	}
	fg.take()
	out, goID = preview18(t, b, fg, testMain, admin("9"))
	if goID != "" || !strings.Contains(out, "nothing to create") {
		t.Fatal(out)
	}
}

// Batch 29: an offshoot with only a mod log gets #start-here, #battles and #mod in its existing FFC BOT category; with
// lfb.pings off the board in #battles doesn't ping, so no Mention All Roles there.
func TestCreateChannelsOffshootPostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	b.cfg().LFB.Pings = map[string]bool{testOff: false}
	fg.channels = `[{"id":"cat1","name":"ffc bot","type":4},{"id":"x","name":"general","type":0},{"id":"offlog","name":"log","type":0}]`
	fg.perms = allCreatePerms &^ (discordgo.PermissionMentionEveryone | discordgo.PermissionManageMessages)
	ownMain(t, b, "9") // batch 43: setup is /admin's: the owner, from the other server
	out, goID := preview18(t, b, fg, testOff, admin("9"))
	if !strings.Contains(out, "the existing category") || !strings.Contains(out, "#battles: battle reports, link announcements") ||
		!strings.Contains(out, "#start-here") || strings.Contains(out, "Manage Messages") || strings.Contains(out, "Battle pings") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testOff, admin("9"), goID))
	calls := fg.take()
	noDMs(t, calls)
	var names []string
	for _, c := range fg.made() {
		names = append(names, c.Name)
		if c.Parent != "cat1" {
			t.Fatal(c)
		}
	}
	if strings.Join(names, ",") != "start-here,battles,mod" {
		t.Fatal(names)
	}
	battles := fg.byName("battles")
	if bot := overwriteOf(battles.Overwrites, "app"); bot.Allow&(discordgo.PermissionMentionEveryone|discordgo.PermissionManageMessages) != 0 ||
		bot.Allow&discordgo.PermissionCreatePrivateThreads == 0 {
		t.Fatal(bot)
	}
	g := b.guild(testOff)
	if g.BattleChannel != battles.ID || g.LinksChannel != battles.ID || g.TournamentChannel != battles.ID || g.LeaderboardChannel != battles.ID ||
		g.LogChannel != "offlog" || g.ModQueueChannel != fg.byName("mod").ID {
		t.Fatalf("%+v", g)
	}
	ctx := context.Background()
	for k, want := range map[string]string{"lfb_channel:": battles.ID, "dashboard_channel:": fg.byName("mod").ID,
		metaPanelChannel: fg.byName("start-here").ID} {
		if v, _ := s.Meta(ctx, k+testOff); v != want {
			t.Fatal(k, v, want)
		}
	}
	waitMeta18(t, s, "dashboard_msg:"+testOff)
	if !strings.Contains(sentText(calls), "ran /mod setup create_channels") { // batch 54: a mod-log line (batch 43: the journal)
		t.Fatal(sentText(calls))
	}
}

// Missing permissions: the answer names them and nothing is created, at the preview and again at Create.
func TestCreateChannelsMissingPermsPostgres(t *testing.T) {
	b, fg, _, _ := bot18(t)
	fg.perms = allCreatePerms &^ (discordgo.PermissionManageRoles | discordgo.PermissionMentionEveryone)
	out, goID := preview18(t, b, fg, testMain, admin("9"))
	if goID != "" || !strings.Contains(out, "**Manage Roles** in") || // batch 29: #battles exists here, so no Mention All Roles

		!strings.Contains(out, "Nothing was created") {
		t.Fatal(out)
	}
	// Taken away between the preview and Create.
	fg.perms = allCreatePerms
	_, goID = preview18(t, b, fg, testMain, admin("9"))
	fg.perms = allCreatePerms &^ discordgo.PermissionManageChannels
	b.onInteraction(b.s, button(testMain, admin("9"), goID))
	if out := sentText(fg.take()); !strings.Contains(out, "**Manage Channels**") || len(fg.made()) != 0 {
		t.Fatal(out)
	}
	// Cancel and an expired preview create nothing either.
	fg.perms = allCreatePerms
	_, goID = preview18(t, b, fg, testMain, admin("9"))
	b.onInteraction(b.s, button(testMain, admin("9"), strings.Replace(goID, "cch:go:", "cch:no:", 1)))
	if out := sentText(fg.take()); !strings.Contains(out, "Cancelled") || len(fg.made()) != 0 {
		t.Fatal(out)
	}
	later := b.now().Add(createChannelsTTL + time.Minute)
	b.now = func() time.Time { return later }
	b.onInteraction(b.s, button(testMain, admin("9"), goID))
	if out := sentText(fg.take()); !strings.Contains(out, "expired") || len(fg.made()) != 0 {
		t.Fatal(out)
	}
	// Mixed with other options: refused, nothing changed.
	b.onInteraction(b.s, slash(testMain, admin("9"), "setup", boolOpt18("create_channels", true), chanOpt("links_channel", "x")))
	if out := sentText(fg.take()); !strings.Contains(out, "on its own") || len(fg.made()) != 0 {
		t.Fatal(out)
	}
}

// A failure halfway: what was created is assigned and listed, the rest stays unset; the next run creates the rest.
func TestCreateChannelsPartialFailurePostgres(t *testing.T) {
	b, fg, _, s := bot18(t)
	ctx := context.Background()
	fg.fail["mod"] = true
	_, goID := preview18(t, b, fg, testMain, admin("9"))
	b.onInteraction(b.s, button(testMain, admin("9"), goID))
	calls := fg.take()
	var names []string
	for _, c := range fg.made() {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "FFC BOT,start-here" {
		t.Fatal(names)
	}
	final := sentText(callsTo(calls, "PATCH", "/webhooks/app/tok2/messages/@original"))
	for _, want := range []string{"Created 1 channel", "Not created", "Missing Permissions", "#mod (notes for mods, mod dashboard)"} {
		if !strings.Contains(final, want) {
			t.Fatalf("%q missing: %s", want, final)
		}
	}
	g := b.guild(testMain)
	if g.ModQueueChannel != "" || g.LinksChannel != "battles" {
		t.Fatalf("%+v", g)
	}
	if v, _ := s.Meta(ctx, metaPanelChannel+testMain); v != fg.byName("start-here").ID {
		t.Fatal("panel", v)
	}
	if v, _ := s.Meta(ctx, "dashboard_channel:"+testMain); v != "" {
		t.Fatal("dashboard points at a channel that wasn't created:", v)
	}
	if !strings.Contains(sentText(callsTo(calls, "POST", "/channels/modlog/messages")), "not created") { // batch 54: the mod log
		t.Fatal(sentText(calls))
	}
	delete(fg.fail, "mod")
	fg.channels = fmt.Sprintf(`[{"id":"%s","name":"FFC BOT","type":4},{"id":"battles","type":0},{"id":"modlog","type":0}]`, fg.byName("FFC BOT").ID)
	out, goID := preview18(t, b, fg, testMain, admin("9"))
	if strings.Contains(out, "• #start-here") || !strings.Contains(out, "• #mod:") || !strings.Contains(out, "the existing category") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, admin("9"), goID))
	fg.take()
	if n := fg.made(); len(n) != 3 || n[2].Name != "mod" {
		t.Fatal(n)
	}
	if b.guild(testMain).ModQueueChannel != fg.byName("mod").ID {
		t.Fatal("mod queue")
	}
	waitMeta18(t, s, "dashboard_msg:"+testMain)
}
