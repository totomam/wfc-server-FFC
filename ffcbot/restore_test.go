package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"
)

// Batch 13: /restore list and /restore resolve|dismiss|undo (batch 16; were /restore-reviews and /restore-review) against a fake game-server bot API (httptest) and a fake Discord
// (an http.RoundTripper under the discordgo session that records every request), through onInteraction.

type discordCall struct {
	Method, Path string
	Body         string
}

type fakeDiscord struct {
	mu    sync.Mutex
	calls []discordCall
}

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	f.mu.Lock()
	f.calls = append(f.calls, discordCall{r.Method, r.URL.Path, string(body)})
	f.mu.Unlock()
	noteDiscordEmoji(r, body) // emoji_policy_test.go
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"1","channel_id":"c"}`)), Request: r}, nil
}

func (f *fakeDiscord) take() []discordCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// sentText: everything the bot sent to Discord, in one string.
func sentText(calls []discordCall) string {
	var b strings.Builder
	for _, c := range calls {
		b.WriteString(c.Method + " " + c.Path + " " + c.Body + "\n")
	}
	return b.String()
}

type fakeServer struct {
	mu      sync.Mutex
	reqs    []string // "METHOD path body"
	answers map[string]func(w http.ResponseWriter)
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path+" "+string(body))
	h := f.answers[r.URL.Path]
	f.mu.Unlock()
	if r.Header.Get("X-Bot-Key") != "k" {
		w.WriteHeader(401)
		return
	}
	if h == nil {
		w.WriteHeader(404)
		return
	}
	h(w)
}

func (f *fakeServer) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.reqs
	f.reqs = nil
	return out
}

func answer(code int, body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

const (
	testMain    = "main"
	testOff     = "off"
	testModRole = "mods"
	testModLog  = "modlog"
	testMod     = "4242"
)

func restoreTestBot(t *testing.T) (*Bot, *fakeDiscord, *fakeServer) {
	t.Helper()
	fd := &fakeDiscord{}
	s, err := discordgo.New("Bot test")
	if err != nil {
		t.Fatal(err)
	}
	s.Client = &http.Client{Transport: fd}
	fs := &fakeServer{answers: map[string]func(http.ResponseWriter){}}
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	b := &Bot{s: s, api: NewServerAPI(srv.URL, "k"), now: time.Now, names: map[string]nameEntry{}}
	b.cfgp.Store(&Config{Guilds: []GuildConfig{
		{GuildID: testMain, Main: true, ModRole: testModRole, LogChannel: testModLog, BattleChannel: "battles"},
		{GuildID: testOff, ModRole: testModRole, LogChannel: "offlog"},
	}})
	return b, fd, fs
}

func member(id string, roles ...string) *discordgo.Member {
	return &discordgo.Member{User: &discordgo.User{ID: id}, Roles: roles}
}

func slash(guild string, m *discordgo.Member, name string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i1", AppID: "app", Token: "tok", Type: discordgo.InteractionApplicationCommand,
		GuildID: guild, ChannelID: "public", Member: m, Data: discordgo.ApplicationCommandInteractionData{Name: name, Options: opts}}}
}

func button(guild string, m *discordgo.Member, customID string) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{ID: "i2", AppID: "app", Token: "tok2", Type: discordgo.InteractionMessageComponent,
		GuildID: guild, ChannelID: "public", Member: m, Data: discordgo.MessageComponentInteractionData{CustomID: customID, ComponentType: discordgo.ButtonComponent}}}
}

func strOpt(name, v string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionString, Value: v}
}

// subOpt: a subcommand with its options (batch 16: /restore, /mod, /match, /tournament-admin).
func subOpt(name string, opts ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionSubCommand, Options: opts}
}

func intOpt(name string, v float64) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionInteger, Value: v}
}

// checkPrivate: every message is an interaction answer (marked ephemeral when it is a new message) or a post in
// the main mod log, which never carries the friend code or a candidate. No DMs, nothing in a public channel.
func checkPrivate(t *testing.T, calls []discordCall, secrets ...string) {
	t.Helper()
	for _, c := range calls {
		switch {
		case strings.HasPrefix(c.Path, "/api/v9/interactions/"):
			var resp struct {
				Type discordgo.InteractionResponseType `json:"type"`
				Data *struct {
					Flags discordgo.MessageFlags `json:"flags"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(c.Body), &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Type == discordgo.InteractionResponseChannelMessageWithSource || resp.Type == discordgo.InteractionResponseDeferredChannelMessageWithSource {
				if resp.Data == nil || resp.Data.Flags&discordgo.MessageFlagsEphemeral == 0 {
					t.Fatalf("a non-ephemeral answer: %s", c.Body)
				}
			}
		case strings.HasPrefix(c.Path, "/api/v9/webhooks/"):
			// edits of the (ephemeral) answer
		case c.Path == "/api/v9/channels/"+testModLog+"/messages", c.Path == "/api/v9/channels/offlog/messages": // batch 21: every mod log
			for _, s := range secrets {
				if strings.Contains(c.Body, s) {
					t.Fatalf("mod log carries %q: %s", s, c.Body)
				}
			}
		default:
			t.Fatalf("unexpected Discord call (DM or public channel?): %s %s %s", c.Method, c.Path, c.Body)
		}
	}
}

func modLogPosts(calls []discordCall) []string {
	var out []string
	for _, c := range calls {
		if c.Path == "/api/v9/channels/"+testModLog+"/messages" {
			out = append(out, c.Body)
		}
	}
	return out
}

const reviewsJSON = `{"reviews":[{"ref":"R-12","id":12,"ingame_name":"Nate","friend_code":"1234-5678-9012","created_at":"2026-12-10T08:00:00Z",
"candidates":[{"request_id":12,"throwaway_profile_id":1900000001,"profile_created_at":"2026-12-10T07:00:00Z","ingame_name":"Nate",
"first_seen_day":"2026-12-09","last_seen_day":"2026-12-10","has_played":false,"battle_sessions":2},
{"request_id":13,"throwaway_profile_id":1900000002,"profile_created_at":null,"ingame_name":null,"first_seen_day":null,"last_seen_day":null,
"has_played":true,"battle_sessions":0}]}]}`

func TestRestoreReviewsPermissions(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, reviewsJSON)
	for _, tc := range []struct {
		guild string
		m     *discordgo.Member
	}{
		{testMain, member("1")}, // a player
		{testOff, member("2")},  // a player in the other server (batch 21: its mods are mods too)
		{testOff, &discordgo.Member{User: &discordgo.User{ID: "3"}, Permissions: discordgo.PermissionManageGuild}}, // admin, not a mod
	} {
		for _, i := range []*discordgo.InteractionCreate{
			slash(tc.guild, tc.m, "restore", subOpt("list")),
			slash(tc.guild, tc.m, "restore", subOpt("dismiss", strOpt("ref", "R-12"))),
			slash(tc.guild, tc.m, "restore", subOpt("resolve", strOpt("ref", "R-12"), intOpt("profile", 1900000001))),
			button(tc.guild, tc.m, rrvNow("rrv:resolve:12:1900000001:"+tc.m.User.ID)),
			button(tc.guild, tc.m, rrvNow("rrv:undo:12:0:"+tc.m.User.ID)),
		} {
			b.onInteraction(b.s, i)
		}
		if reqs := fs.take(); len(reqs) != 0 {
			t.Fatalf("%s %+v reached the game server: %v", tc.guild, tc.m, reqs)
		}
		calls := fd.take()
		checkPrivate(t, calls)
		if len(modLogPosts(calls)) != 0 || !strings.Contains(sentText(calls), "mods") {
			t.Fatalf("refusal: %s", sentText(calls))
		}
	}
}

func TestRestoreReviewsList(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(200, reviewsJSON)
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "restore", subOpt("list")))
	if reqs := fs.take(); len(reqs) != 2 || !strings.HasPrefix(reqs[0], "GET /api/ffc/bot/restore_reviews") {
		t.Fatal(reqs)
	}
	calls := fd.take()
	checkPrivate(t, calls)
	out := sentText(calls)
	for _, want := range []string{"R-12", "Nate", "123456 789012", "1900000001", "2026-12-09 to 2026-12-10", "2 battles",
		"1900000002", "gone", "can't be picked"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q: %s", want, out)
		}
	}
	if len(modLogPosts(calls)) != 0 {
		t.Fatal("the list went to the mod log")
	}

	// The game server down.
	fs.answers["/api/ffc/bot/restore_reviews"] = nil
	b.onInteraction(b.s, slash(testMain, member(testMod, testModRole), "restore", subOpt("list")))
	fs.take()
	if out := sentText(fd.take()); !strings.Contains(out, "can't do this yet") || strings.Contains(out, "batch") {
		t.Fatal(out)
	}
}

func TestRestoreReviewResolveNeedsConfirm(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`) // batch 54: the own-restore check
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-12","request_id":13,"throwaway_profile_id":1900000001,"restored_profile_id":123456789,"friend_code":"1234-5678-9012"}`)
	mod := member(testMod, testModRole)

	// The command only asks: nothing reaches the game server until the button.
	b.onInteraction(b.s, slash(testMain, mod, "restore", subOpt("resolve", strOpt("ref", "r-12"), intOpt("profile", 1900000001))))
	if reqs := withoutCheckReads(fs.take()); len(reqs) != 0 {
		t.Fatal("resolved without a confirm:", reqs)
	}
	calls := fd.take()
	checkPrivate(t, calls)
	prompt := sentText(calls)
	confirmText, _ := json.Marshal(RestoreConfirmText)
	if !strings.Contains(prompt, strings.Trim(string(confirmText), `"`)) || !strings.Contains(prompt, "rrv:resolve:12:1900000001:"+testMod) {
		t.Fatalf("prompt: %s", prompt)
	}

	// Another mod can't press this mod's button.
	b.onInteraction(b.s, button(testMain, member("777", testModRole), rrvNow("rrv:resolve:12:1900000001:"+testMod)))
	if reqs := fs.take(); len(reqs) != 0 {
		t.Fatal("someone else's button acted:", reqs)
	}
	fd.take()

	b.onInteraction(b.s, button(testMain, mod, rrvNow("rrv:resolve:12:1900000001:"+testMod)))
	reqs := withoutCheckReads(fs.take())
	if len(reqs) != 1 || !strings.HasPrefix(reqs[0], "POST /api/ffc/bot/restore_review ") {
		t.Fatal(reqs)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(strings.SplitN(reqs[0], " ", 3)[2]), &sent); err != nil || sent["mod_id"] != testMod || sent["ref"] != float64(12) ||
		sent["profile_id"] != float64(1900000001) || sent["dismiss"] != nil {
		t.Fatal(reqs[0], err)
	}
	calls = fd.take()
	checkPrivate(t, calls, "123456", "789012", "1234-5678", "1900000001", "Nate")
	logs := modLogPosts(calls)
	if len(logs) != 1 || !strings.Contains(logs[0], "R-12") || !strings.Contains(logs[0], "gave the old friend code") || !strings.Contains(logs[0], `"parse":[]`) {
		t.Fatalf("mod log: %v", logs)
	}
	if out := sentText(calls); !strings.Contains(out, "123456 789012") || !strings.Contains(out, `"components":[]`) {
		t.Fatalf("the confirm message isn't replaced by the outcome: %s", out)
	}

	// A refusal: shown to the mod, nothing in the mod log.
	fs.answers["/api/ffc/bot/restore_review"] = answer(409, `{"error":"candidate_has_played"}`)
	b.onInteraction(b.s, button(testMain, mod, rrvNow("rrv:resolve:12:1900000001:"+testMod)))
	fs.take()
	calls = fd.take()
	if len(modLogPosts(calls)) != 0 || !strings.Contains(sentText(calls), "has played matches") {
		t.Fatal(sentText(calls))
	}

	// Bad input never reaches the server.
	for _, i := range []*discordgo.InteractionCreate{
		slash(testMain, mod, "restore", subOpt("resolve", strOpt("ref", "R-12"))),
		slash(testMain, mod, "restore", subOpt("dismiss", strOpt("ref", "twelve"))),
		button(testMain, mod, rrvNow("rrv:resolve:12:0:"+testMod)),
		button(testMain, mod, rrvNow("rrv:steal:12:1:"+testMod)),
	} {
		b.onInteraction(b.s, i)
	}
	if reqs := fs.take(); len(reqs) != 0 {
		t.Fatal(reqs)
	}
	fd.take()
}

func TestRestoreReviewDismissAndUndo(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-14","dismissed":true}`)
	fs.answers["/api/ffc/bot/restore_review/undo"] = answer(200, `{"restored_profile_id":123456789,"throwaway_profile_id":1900000001}`)
	mod := member(testMod, testModRole)

	// Batch 21: a mod of the other approved server acts too; the decision goes to every server's mod log.
	b.onInteraction(b.s, slash(testOff, mod, "restore", subOpt("dismiss", strOpt("ref", "R-14"))))
	if reqs := fs.take(); len(reqs) != 1 || !strings.Contains(reqs[0], `"dismiss":true`) || !strings.Contains(reqs[0], `"mod_id":"`+testMod+`"`) {
		t.Fatal(reqs)
	}
	calls := fd.take()
	checkPrivate(t, calls)
	if logs := modLogPosts(calls); len(logs) != 1 || !strings.Contains(logs[0], "closed restore request") || !strings.Contains(logs[0], "R-14") {
		t.Fatal(logs)
	}
	if !strings.Contains(sentText(calls), "POST /api/v9/channels/offlog/messages") {
		t.Fatal("the other server's mod log:", sentText(calls))
	}

	// Undo: a confirm first, then the server's undo by R-code.
	b.onInteraction(b.s, slash(testMain, mod, "restore", subOpt("undo", strOpt("ref", "R-12"))))
	if reqs := fs.take(); len(reqs) != 0 {
		t.Fatal("undo without a confirm:", reqs)
	}
	if out := sentText(fd.take()); !strings.Contains(out, "rrv:undo:12:0:"+testMod) {
		t.Fatal(out)
	}
	b.onInteraction(b.s, button(testMain, mod, rrvNow("rrv:undo:12:0:"+testMod)))
	if reqs := fs.take(); len(reqs) != 1 || !strings.HasPrefix(reqs[0], "POST /api/ffc/bot/restore_review/undo ") || strings.Contains(reqs[0], "force") {
		t.Fatal(reqs)
	}
	calls = fd.take()
	checkPrivate(t, calls, "1900000001", "123456789")
	if logs := modLogPosts(calls); len(logs) != 1 || !strings.Contains(logs[0], "took back the friend code") {
		t.Fatal(logs)
	}
	fs.answers["/api/ffc/bot/restore_review/undo"] = answer(409, `{"error":"restore_has_activity"}`)
	b.onInteraction(b.s, button(testMain, mod, rrvNow("rrv:undo:12:0:"+testMod)))
	fs.take()
	if calls := fd.take(); len(modLogPosts(calls)) != 0 || !strings.Contains(sentText(calls), "Tell @totomam") {
		t.Fatal(sentText(calls))
	}
}

func TestRestoreReviewTexts(t *testing.T) {
	for in, want := range map[string]int64{"R-12": 12, "r-12": 12, " R12 ": 12, "12": 12} {
		if got, ok := ParseRestoreRef(in); !ok || got != want {
			t.Fatal(in, got, ok)
		}
	}
	for _, bad := range []string{"", "R-", "R-0", "R--1", "X-12", "R-1x"} {
		if _, ok := ParseRestoreRef(bad); ok {
			t.Fatal("accepted", bad)
		}
	}
	if a, r, p, m, at, ok := parseRestoreConfirm("rrv:resolve:12:1900000001:42:1800000000"); !ok || a != "resolve" || r != 12 || p != 1900000001 || m != "42" ||
		at.Unix() != 1800000000 {
		t.Fatal(a, r, p, m, ok)
	}
	for _, bad := range []string{"rrv:resolve:12:0:42", "rrv:undo:0:0:42", "rrv:x:12:1:42", "rrv:resolve:12:1", "forget:1:yes", "rrv:resolve:12:1:42:x"} {
		if _, _, _, _, _, ok := parseRestoreConfirm(bad); ok {
			t.Fatal("accepted", bad)
		}
	}
	if RestoreReviewsText(nil) != "No restore requests are waiting." {
		t.Fatal("empty list")
	}
	// A long queue stays one Discord message.
	var many []RestoreReview
	for k := 0; k < restoreReviewsShown; k++ {
		many = append(many, RestoreReview{Ref: "R-1", InGameName: strings.Repeat("N", 40), FriendCode: "1234-5678-9012",
			Candidates: []RestoreCandidate{{ThrowawayProfileID: 1}, {ThrowawayProfileID: 2}, {ThrowawayProfileID: 3}}})
	}
	if s := RestoreReviewsText(many); utf8.RuneCountInString(s) > 1900 {
		t.Fatal("list too long:", utf8.RuneCountInString(s))
	}
	for _, code := range []string{"review_not_found", "review_closed", "not_a_candidate", "candidate_gone", "candidate_has_played",
		"candidate_already_restored", "invalid_friend_code", "friend_code_in_use", "friend_code_has_leftover_data", "restore_conflict",
		"review_not_resolved", "already_undone", "restore_has_activity"} {
		if s := restoreErrorText(&APIError{Status: 409, Code: code}, 12, 5); strings.Contains(s, code) || s == "" {
			t.Fatalf("%s has no text of its own: %s", code, s)
		}
	}
	if h := HelpText(&GuildConfig{GuildID: "1", Main: true}); !strings.Contains(HelpTopic(nil, HelpMods), "`/mod restore`") || !strings.Contains(h, "never DMs") ||
		utf8.RuneCountInString(h) > 4000 {
		t.Fatal("help:", utf8.RuneCountInString(h))
	}
	names := map[string]bool{}
	for _, c := range commands {
		names[c.Name] = true
	}
	if names["restore"] || names["restore-reviews"] || names["restore-review"] || !names["mod"] { // batch 29: /mod restore
		t.Fatal("commands not registered")
	}
}
