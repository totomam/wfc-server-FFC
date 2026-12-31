package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 31: /mod unlink-player answered "Unlinked 0 profile(s)" (2026-12-14 01:04, the owner on themselves) because a
// failed unlink was dropped without a trace. These tests send the interaction exactly as Discord sends it (JSON,
// decoded by discordgo) through onInteraction, against a fake game-server bot API that can fail single profiles.

const b31Owner = "100000000000000031"

// b31API: GET profiles answers profiles; POST unlink answers unlinkStatus/unlinkBody per profile id (default 200
// {"unlinked":true}).
type b31API struct {
	mu       sync.Mutex
	profiles string
	fail     map[uint32]func(w http.ResponseWriter)
	unlinks  []map[string]any
	delay    time.Duration // profiles answer after this
}

func (f *b31API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Bot-Key") != "k" {
		w.WriteHeader(401)
		return
	}
	switch r.URL.Path {
	case "/api/ffc/bot/profiles":
		f.mu.Lock()
		d := f.delay
		f.mu.Unlock()
		time.Sleep(d)
		answer(200, f.profiles)(w)
	case "/api/ffc/bot/unlink":
		var req map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.unlinks = append(f.unlinks, req)
		h := f.fail[uint32(req["profile_id"].(float64))]
		f.mu.Unlock()
		if h != nil {
			h(w)
			return
		}
		answer(200, `{"unlinked":true}`)(w)
	default:
		w.WriteHeader(404)
	}
}

func (f *b31API) got() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.unlinks
	f.unlinks = nil
	return out
}

func (f *b31API) setFail(m map[uint32]func(http.ResponseWriter)) {
	f.mu.Lock()
	f.fail = m
	f.mu.Unlock()
}

func b31Bot(t *testing.T, api *b31API) (*Bot, *fakeDiscord) {
	t.Helper()
	b, fd, _ := restoreTestBot(t)
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	b.api = NewServerAPI(srv.URL, "k")
	return b, fd
}

func b31Profile(pid, name, fc string) string {
	return `{"profile_id":` + pid + `,"discord_id":"` + b31Owner + `","name":"` + name + `","ign":"` + name + `","lb_name":"","friend_code":"` + fc +
		`","device":"3ds","linked_at":"2026-12-01T00:00:00Z","banned":false}`
}

// b31Slash: "/mod unlink-player user:<target> [friend_code:<fc>]" by member (with the mod role) as Discord's JSON.
func b31Slash(t *testing.T, member, target, fc string) *discordgo.InteractionCreate {
	t.Helper()
	opts := `[{"type":6,"name":"user","value":"` + target + `"}`
	if fc != "" {
		opts += `,{"type":3,"name":"friend_code","value":"` + fc + `"}`
	}
	opts += `]`
	raw := `{"id":"i31","application_id":"app","type":2,"token":"tok","guild_id":"` + testMain + `","channel_id":"public",
	"member":{"user":{"id":"` + member + `","username":"totomam"},"roles":["` + testModRole + `"],"permissions":"2147483647"},
	"data":{"id":"cmd","name":"mod","type":1,"options":[{"type":1,"name":"unlink-player","options":` + opts + `}],
	"resolved":{"users":{"` + target + `":{"id":"` + target + `","username":"totomam"}}}}}`
	var i discordgo.InteractionCreate
	if err := json.Unmarshal([]byte(raw), &i); err != nil {
		t.Fatal(err)
	}
	return &i
}

// b31Reply: the deferred answer's final text.
func b31Reply(t *testing.T, calls []discordCall) string {
	t.Helper()
	for k := len(calls) - 1; k >= 0; k-- {
		if calls[k].Method == "PATCH" && strings.HasSuffix(calls[k].Path, "/messages/@original") {
			var e struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal([]byte(calls[k].Body), &e)
			return e.Content
		}
	}
	t.Fatal("no reply:", sentText(calls))
	return ""
}

// b31Unlink: /mod unlink-player by mod for target with fc ("" = "all", batch 55: a game must be picked), then Yes on
// the prompt (batch 55, U5): nothing is unlinked before it. Returns the calls of the press.
func b31Unlink(t *testing.T, b *Bot, fd *fakeDiscord, api *b31API, mod, target, fc string) []discordCall {
	t.Helper()
	if fc == "" {
		fc = unlinkAll
	}
	b.onInteraction(b.s, b31Slash(t, mod, target, fc))
	calls := fd.take()
	if len(api.got()) != 0 {
		t.Fatal("unlinked before Yes:", sentText(calls))
	}
	var yes string
	for _, id := range customIDs(calls) {
		if strings.HasPrefix(id, "x17:ul:") {
			yes = id
		}
	}
	if yes == "" {
		return calls // no prompt (a refusal): its calls
	}
	b.onInteraction(b.s, button(testMain, member(mod, testModRole), yes))
	return fd.take()
}

func TestBatch31ModUnlinkPlayerSelf(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`}
	b, fd := b31Bot(t, api)
	calls := b31Unlink(t, b, fd, api, b31Owner, b31Owner, "")
	if u := api.got(); len(u) != 1 || u[0]["profile_id"] != float64(1900000004) || u[0]["mod"] != true || u[0]["discord_id"] != b31Owner {
		t.Fatalf("%+v", u)
	}
	if r := b31Reply(t, calls); r != "Unlinked 1 game from <@"+b31Owner+">." {
		t.Fatal(r)
	}
}

func TestBatch31ModUnlinkPlayerFailuresNamed(t *testing.T) {
	for _, fail := range []func(http.ResponseWriter){
		answer(500, `{"error":"database_error"}`),
		answer(200, `{"unlinked":false}`),
		answer(429, `{"error":"failed_authentication"}`),
	} {
		api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `,` +
			b31Profile("1900000007", "Second", "210987654321") + `]}`,
			fail: map[uint32]func(http.ResponseWriter){1900000004: fail}}
		b, fd := b31Bot(t, api)
		calls := b31Unlink(t, b, fd, api, testMod, b31Owner, "")
		if u := api.got(); len(u) != 2 {
			t.Fatalf("%+v", u)
		}
		r := b31Reply(t, calls)
		if !strings.HasPrefix(r, "Unlinked 1 game from <@"+b31Owner+">.") || !strings.Contains(r, "Couldn't unlink: **Toto** (123456 789012)") ||
			strings.Contains(r, "Second") {
			t.Fatal(r)
		}
		if !strings.Contains(sentText(calls), "1 failed.") {
			t.Fatal(sentText(calls))
		}
	}
	// Every unlink fails: 0 unlinked and every profile named, never a bare "Unlinked 0 profile(s)".
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`,
		fail: map[uint32]func(http.ResponseWriter){1900000004: answer(500, `{"error":"database_error"}`)}}
	b, fd := b31Bot(t, api)
	if r := b31Reply(t, b31Unlink(t, b, fd, api, b31Owner, b31Owner, "")); !strings.Contains(r, "Couldn't unlink: **Toto**") {
		t.Fatal(r)
	}
}

func TestBatch31ModUnlinkPlayerNothingLinkedAndFriendCode(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[]}`}
	b, fd := b31Bot(t, api)
	if r, u := b31Reply(t, b31Unlink(t, b, fd, api, testMod, b31Owner, "")), api.got(); r != "<@"+b31Owner+"> has no linked game." || len(u) != 0 {
		t.Fatal(r, u)
	}
	// friend_code picks one profile of two.
	api = &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `,` +
		b31Profile("1900000007", "Second", "210987654321") + `]}`}
	b, fd = b31Bot(t, api)
	if r, u := b31Reply(t, b31Unlink(t, b, fd, api, testMod, b31Owner, "2109 8765 4321")), api.got(); r != "Unlinked 1 game from <@"+b31Owner+">." || len(u) != 1 ||
		u[0]["profile_id"] != float64(1900000007) {
		t.Fatal(r, u)
	}
}

// /settings unlink (the player's own unlink) already reported a failure; it stays that way through the router.
func TestBatch31SettingsUnlink(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`}
	b, fd := b31Bot(t, api)
	b.onInteraction(b.s, slash(testMain, member(b31Owner), "settings", strOpt("unlink", "1234 5678 9012")))
	if r, u := b31Reply(t, fd.take()), api.got(); !strings.HasPrefix(r, "Unlinked **Toto**") || len(u) != 1 || u[0]["mod"] != false {
		t.Fatal(r, u)
	}
	api.setFail(map[uint32]func(http.ResponseWriter){1900000004: answer(500, `{"error":"database_error"}`)})
	b.onInteraction(b.s, slash(testMain, member(b31Owner), "settings", strOpt("unlink", "1234 5678 9012")))
	if r := b31Reply(t, fd.take()); r != "Couldn't unlink that game. Try again in a minute." {
		t.Fatal(r)
	}
}

// Nothing linked: no unlink call, no linked-role removal and no mod-log line (fc907d4 did both).
func TestBatch31ModUnlinkPlayerNothingLinkedChangesNothing(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[]}`}
	b, fd := b31Bot(t, api)
	kv := &memKV{m: map[string]string{metaLinkedRole + testMain: "r1"}}
	b.ux.meta = kv
	calls := b31Unlink(t, b, fd, api, testMod, b31Owner, "")
	if r := b31Reply(t, calls); r != "<@"+b31Owner+"> has no linked game." || len(api.got()) != 0 {
		t.Fatal(r)
	}
	for _, c := range calls {
		if strings.Contains(c.Path, "/roles/") || strings.Contains(c.Path, "/channels/") {
			t.Fatal("changed something:", sentText(calls))
		}
	}
	// With a profile, the last one going takes the linked role (as before).
	api = &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`}
	b, fd = b31Bot(t, api)
	b.ux.meta = kv
	if out := sentText(b31Unlink(t, b, fd, api, testMod, b31Owner, "")); !strings.Contains(out, "DELETE /api/v9/guilds/main/members/"+b31Owner+"/roles/r1") ||
		!strings.Contains(out, "unlinked 1 game") {
		t.Fatal(out)
	}
}

// displayName of "" asks Discord nothing.
func TestBatch31DisplayNameEmptyID(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	if n := b.displayName(testMain, ""); n != "" {
		t.Fatal(n)
	}
	if c := fd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
}

// b31Log captures the standard logger's output for the rest of the test.
type b31Log struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (l *b31Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *b31Log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureLog(t *testing.T) *b31Log {
	t.Helper()
	l := &b31Log{}
	prev := log.Writer()
	log.SetOutput(l)
	t.Cleanup(func() { log.SetOutput(prev) })
	return l
}

// Errors that were dropped without a trace are logged: modded results (auto result and the form's prefill), the
// link post, /settings unlink.
func TestBatch31DroppedErrorsLogged(t *testing.T) {
	lg := captureLog(t)
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/results"] = answer(500, `{"error":"database_error"}`)
	m := &Match{ID: 77, A: "1", B: "2", APID: 11, BPID: 12, StartedAt: time.Now().Add(-time.Hour), EndedAt: time.Now()}
	m.Report = Report{EndedAt: m.EndedAt, State: StatePending}
	rs, err := b.moddedResults(context.Background(), m)
	b.applyModdedResults(context.Background(), m, rs, err)
	if s := b.moddedSuggestion(m); s != "" {
		t.Fatal(s)
	}
	if out := lg.String(); !strings.Contains(out, "modded results of match 77: server API 500 database_error") ||
		!strings.Contains(out, "modded score suggestion for match 77: server API 500 database_error") {
		t.Fatal(out)
	}
	// The link post: the profiles lookup fails, or the profile isn't theirs any more.
	cfg := *b.cfg()
	cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
	cfg.Guilds[0].LinksChannel = "links"
	b.cfgp.Store(&cfg)
	fs.answers["/api/ffc/bot/profiles"] = answer(500, `{"error":"database_error"}`)
	b.announceLink(context.Background(), LinkRequest{RequestID: 5, DiscordID: "1", GuildID: testMain, ProfileID: 11})
	fs.answers["/api/ffc/bot/profiles"] = answer(200, `{"profiles":[]}`)
	b.announceLink(context.Background(), LinkRequest{RequestID: 6, DiscordID: "1", GuildID: testMain, ProfileID: 11})
	if out := lg.String(); !strings.Contains(out, "link announce of 1 (request 5): profiles: server API 500 database_error; not posted") ||
		!strings.Contains(out, "link announce of 1 (request 6): profile 11 isn't linked to them any more; not posted") {
		t.Fatal(out)
	}
	if c := fd.take(); len(c) != 0 {
		t.Fatal(sentText(c))
	}
	// /settings unlink: the user is told, and the log has the error.
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`,
		fail: map[uint32]func(http.ResponseWriter){1900000004: answer(500, `{"error":"database_error"}`)}}
	b, fd = b31Bot(t, api)
	b.onInteraction(b.s, slash(testMain, member(b31Owner), "settings", strOpt("unlink", "1234 5678 9012")))
	if r := b31Reply(t, fd.take()); r != "Couldn't unlink that game. Try again in a minute." {
		t.Fatal(r)
	}
	if out := lg.String(); !strings.Contains(out, "unlink "+b31Owner+": profile 1900000004: ok=false err=server API 500 database_error") {
		t.Fatal(out)
	}
}

// b31Prompt: a button press on a private prompt whose message carries that button.
func b31Prompt(guild string, m *discordgo.Member, customID string) *discordgo.InteractionCreate {
	i := button(guild, m, customID)
	i.Message = &discordgo.Message{ID: "prompt", Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{Label: "x", Style: discordgo.DangerButton, CustomID: customID}}}}}
	return i
}

// checkUpdatedInPlace: the button was answered with UpdateMessage (type 7) without buttons, the outcome edits that
// message, and nothing is sent as a new followup.
func checkUpdatedInPlace(t *testing.T, calls []discordCall, outcome string, buttonsBack bool) {
	t.Helper()
	out := sentText(calls)
	cb := callsTo(calls, "POST", "/interactions/i2/tok2/callback")
	if len(cb) != 1 || !strings.Contains(cb[0].Body, `"type":7`) || !strings.Contains(cb[0].Body, `"components":[]`) {
		t.Fatal("not updated in place:", out)
	}
	if len(callsTo(calls, "POST", "/webhooks/app/tok2")) != 0 {
		t.Fatal("a followup:", out)
	}
	ed := callsTo(calls, "PATCH", "/webhooks/app/tok2/messages/@original")
	if len(ed) == 0 || !strings.Contains(ed[len(ed)-1].Body, outcome) {
		t.Fatal(out)
	}
	if last := ed[len(ed)-1].Body; strings.Contains(last, `"components":[]`) == buttonsBack {
		t.Fatal("buttons:", last)
	}
}

// forget_me confirm: the button goes at once; a failure that can be retried puts it back.
func TestBatch31ForgetConfirmUpdatesPrompt(t *testing.T) {
	lg := captureLog(t)
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`,
		fail: map[uint32]func(http.ResponseWriter){1900000004: answer(500, `{"error":"database_error"}`)}}
	b, fd := b31Bot(t, api)
	b.onInteraction(b.s, b31Prompt(testMain, member(b31Owner), "forget:"+b31Owner+":yes"))
	checkUpdatedInPlace(t, fd.take(), "Couldn't unlink all your games. Nothing else was deleted", true)
	if !strings.Contains(lg.String(), "forget-me "+b31Owner+": unlink 1900000004: ok=false err=server API 500 database_error") {
		t.Fatal(lg.String())
	}
}

// LeaderboardPageOf with Top: "top N of M" and where the rest is; a board that fits on one page is unchanged.
func TestBatch31BoardTop(t *testing.T) {
	var board []*PlayerRating
	for k := 0; k < 25; k++ {
		board = append(board, &PlayerRating{DiscordID: fmt.Sprint(k), Rating: 1100 - float64(k)})
	}
	s := LeaderboardPageOf(board, nil, nil, 1, 20, "", 0, BoardView{Days: 14, Top: true})
	if !strings.HasPrefix(s, "**FFC leaderboard** · rating · W–L–D · top 20 of 25\n") || strings.Contains(s, "page") ||
		!strings.HasSuffix(s, "-# Everyone: `/leaderboard`. Not listed? See "+HelpRef(HelpRating)+".") {
		t.Fatal(s)
	}
	if s := LeaderboardPageOf(board[:5], nil, nil, 1, 20, "", 0, BoardView{Days: 14, Top: true}); s != LeaderboardPageOf(board[:5], nil, nil, 1, 20, "", 0, BoardView{Days: 14}) {
		t.Fatal(s)
	}
	if s := LeaderboardPageOf(board, nil, nil, 1, 20, "", 0, BoardView{Days: 14}); !strings.Contains(s, " · page 1/2\n") {
		t.Fatal(s)
	}
}

// /help mods says what /mod match create does: it enters the result at once (no preview); set-score and void
// preview first.
func TestBatch31HelpModsMatchCreate(t *testing.T) {
	s := HelpTopic(nil, HelpMods)
	if !strings.Contains(s, "`/mod match fix-score`, `cancel`, `enter`: fix a score, cancel a match, enter one the server missed") || // batch 43
		strings.Contains(s, "create|set-score") {
		t.Fatal(s)
	}
}

// /mod stays at Manage Messages (Discord can't say "or Manage Server"); an admin with Manage Server only can read
// /help mods, which says how to see /mod.
func TestBatch31ModVisibility(t *testing.T) {
	var mod *discordgo.ApplicationCommand
	for _, c := range commands {
		if c.Name == "mod" {
			mod = c
		}
	}
	if mod == nil || mod.DefaultMemberPermissions == nil || *mod.DefaultMemberPermissions != discordgo.PermissionManageMessages {
		t.Fatal(mod)
	}
	b, fd, _ := restoreTestBot(t)
	adm := member("5")
	adm.Permissions = discordgo.PermissionManageGuild
	b.onInteraction(b.s, slash(testMain, adm, "help", strOpt("topic", HelpMods)))
	// Batch 43: the admin hint left /help mods (owner matters are /admin's); the topic still answers privately.
	if out := sentText(fd.take()); !strings.Contains(out, "How to mod") || strings.Contains(out, "Integrations") || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
}

// /settings unlink:X forget_me:False unlinks (False is the same as not giving forget_me); with forget_me:True it is
// still refused (each on its own).
func TestBatch31SettingsUnlinkForgetFalse(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`}
	b, fd := b31Bot(t, api)
	for _, v := range []bool{false, true} {
		raw := fmt.Sprintf(`{"id":"i31","application_id":"app","type":2,"token":"tok","guild_id":"main","channel_id":"public",
		"member":{"user":{"id":"%s"},"roles":[],"permissions":"0"},
		"data":{"id":"cmd","name":"settings","type":1,"options":[{"type":3,"name":"unlink","value":"1234 5678 9012"},{"type":5,"name":"forget_me","value":%v}]}}`, b31Owner, v)
		var i discordgo.InteractionCreate
		if err := json.Unmarshal([]byte(raw), &i); err != nil {
			t.Fatal(err)
		}
		b.onInteraction(b.s, &i)
		calls := fd.take()
		u := api.got()
		if !v {
			if r := b31Reply(t, calls); !strings.HasPrefix(r, "Unlinked **Toto**") || len(u) != 1 {
				t.Fatal(r, u)
			}
		} else if out := sentText(calls); !strings.Contains(out, "Use `unlink` or `forget_me` on its own.") || len(u) != 0 {
			t.Fatal(out, u)
		}
	}
}

func (f *b31API) setDelay(d time.Duration) {
	f.mu.Lock()
	f.delay = d
	f.mu.Unlock()
}

// b31Autocomplete: an autocomplete request as Discord sends it, the option name focused with typed.
func b31Autocomplete(t *testing.T, command, option, typed string) *discordgo.InteractionCreate {
	t.Helper()
	raw := `{"id":"a31","application_id":"app","type":4,"token":"atok","guild_id":"main","channel_id":"public",
	"member":{"user":{"id":"` + b31Owner + `"},"roles":[],"permissions":"0"},
	"data":{"id":"cmd","name":"` + command + `","type":1,"options":[{"type":3,"name":"` + option + `","value":"` + typed + `","focused":true}]}}`
	var i discordgo.InteractionCreate
	if err := json.Unmarshal([]byte(raw), &i); err != nil {
		t.Fatal(err)
	}
	return &i
}

// Autocomplete gives the game server pickerTimeout (2 s), within Discord's 3 s: a slow server gets the last list
// the player's autocomplete saw, else no suggestions; never a late answer.
func TestBatch31AutocompleteSlowServer(t *testing.T) {
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`}
	b, fd := b31Bot(t, api)
	answerOf := func(i *discordgo.InteractionCreate) (string, time.Duration) {
		start := time.Now()
		b.onInteraction(b.s, i)
		took := time.Since(start)
		cb := callsTo(fd.take(), "POST", "/interactions/a31/atok/callback")
		if len(cb) != 1 || !strings.Contains(cb[0].Body, `"type":8`) {
			t.Fatal(cb)
		}
		return cb[0].Body, took
	}
	for _, c := range [][2]string{{"settings", "unlink"}, {"code", "name"}} {
		// Fast: the list, and it is remembered.
		api.setDelay(0)
		if body, _ := answerOf(b31Autocomplete(t, c[0], c[1], "")); !strings.Contains(body, "Toto") {
			t.Fatal(c, body)
		}
		// Slow (past the 2 s): the remembered list, in time.
		api.setDelay(2500 * time.Millisecond)
		if body, took := answerOf(b31Autocomplete(t, c[0], c[1], "")); !strings.Contains(body, "Toto") || took > 2700*time.Millisecond {
			t.Fatal(c, took, body)
		}
	}
	// Nothing remembered: no suggestions, in time.
	b.acProf = acProfileCache{}
	if body, took := answerOf(b31Autocomplete(t, "settings", "unlink", "")); strings.Contains(body, "Toto") || took > 2700*time.Millisecond {
		t.Fatal(took, body)
	}
	api.setDelay(0)
}

// The R-code pickers: past the 30 s cache, a failing game server gives the last list (up to acKeep old), not none.
func TestBatch31RestoreReviewsStaleOnError(t *testing.T) {
	b, _, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_reviews"] = answer(500, `{"error":"database_error"}`)
	pickerCache.mu.Lock()
	prev, prevAt := pickerCache.reviews, pickerCache.reviewsAt
	pickerCache.reviews, pickerCache.reviewsAt = []RestoreReview{{Ref: "R-7", ID: 7}}, time.Now().Add(-time.Minute)
	pickerCache.mu.Unlock()
	t.Cleanup(func() {
		pickerCache.mu.Lock()
		pickerCache.reviews, pickerCache.reviewsAt = prev, prevAt
		pickerCache.mu.Unlock()
	})
	if rs, err := b.restoreReviewsCached(context.Background()); err != nil || len(rs) != 1 || rs[0].Ref != "R-7" {
		t.Fatal(rs, err)
	}
	pickerCache.mu.Lock()
	pickerCache.reviewsAt = time.Now().Add(-acKeep - time.Minute)
	pickerCache.mu.Unlock()
	if rs, err := b.restoreReviewsCached(context.Background()); err == nil || rs != nil {
		t.Fatal(rs, err)
	}
}

// Double elimination, the E2E report "after forfeiting a player, the losers bracket still shows #4 carol vs ?": the
// "?" is the loser of a winners set not played yet, and the walkover is applied when the dropped player's slot
// becomes known (ResolveDoubleElim runs on every advance with the dropped set).
func TestBatch31DoubleElimWalkoverWhenOpponentArrives(t *testing.T) {
	find := func(ms []*TMatch, br string, round int, who string) *TMatch {
		for _, m := range ms {
			if m.Bracket == br && m.Round == round && (who == "" || m.A == who || m.B == who) {
				return m
			}
		}
		t.Fatalf("no %s%d match with %q", br, round, who)
		return nil
	}
	play := func(m *TMatch, w string) {
		l := m.A
		if w == m.A {
			l = m.B
		}
		m.State, m.Winner, m.Loser, m.DecidedBy = TMDone, w, l, "play"
	}
	seeds := []string{"alice", "bob", "carol", "dave"}
	ms := NewDoubleElim(4, true)
	dropped := map[string]bool{}
	ResolveDoubleElim(ms, seeds, dropped)
	play(find(ms, BracketWinners, 1, "bob"), "bob")
	dropped["bob"] = true // the mod forfeits bob, who is waiting for the winners final
	ResolveDoubleElim(ms, seeds, dropped)
	l1 := find(ms, BracketLosers, 1, "carol")
	other := find(ms, BracketWinners, 1, "alice")
	if l1.State != TMWaiting || (l1.A != "" && l1.B != "") || other.State == TMDone {
		t.Fatalf("carol should wait for the loser of alice vs dave: %+v / %+v", l1, other)
	}
	// alice beats dave: the winners final goes to alice by walkover, the losers round 1 opens (nobody dropped),
	// and bob's losers slot is a walkover as soon as its other player is known.
	play(other, "alice")
	ResolveDoubleElim(ms, seeds, dropped)
	if wf := find(ms, BracketWinners, 2, ""); wf.State != TMDone || wf.Winner != "alice" || !wf.Forfeit {
		t.Fatalf("%+v", wf)
	}
	if l1.State != TMPlayable || !((l1.A == "dave" && l1.B == "carol") || (l1.A == "carol" && l1.B == "dave")) {
		t.Fatalf("%+v", l1)
	}
	play(l1, "carol")
	ResolveDoubleElim(ms, seeds, dropped)
	if l2 := find(ms, BracketLosers, 2, ""); l2.State != TMDone || l2.Winner != "carol" || l2.Loser != "bob" || !l2.Forfeit {
		t.Fatalf("%+v", l2)
	}
	if gf := find(ms, BracketFinal, 1, ""); gf.State != TMPlayable || gf.A != "alice" || gf.B != "carol" {
		t.Fatalf("%+v", gf)
	}
	// A player forfeited before their first set: the set and the losers slot are walkovers at once.
	ms = NewDoubleElim(4, true)
	dropped = map[string]bool{"dave": true}
	ResolveDoubleElim(ms, seeds, dropped)
	play(find(ms, BracketWinners, 1, "bob"), "bob")
	ResolveDoubleElim(ms, seeds, dropped)
	if l := find(ms, BracketLosers, 1, "carol"); l.State != TMDone || l.Winner != "carol" || l.Loser != "dave" || !l.Forfeit {
		t.Fatalf("%+v", l)
	}
}
