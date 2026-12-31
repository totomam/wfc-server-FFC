package main

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Batch 36 (A3): the Agree buttons carry the plain check mark in the label (no button emoji) and stay within
// Discord's 80 characters with the longest names and claims.
func TestBatch36AgreeLabelCheck(t *testing.T) {
	n := strings.Repeat("N", 40)
	for _, both := range []bool{false, true} {
		l := AgreeLabel(sc(99, 98, 97), n, n, n, both)
		if !strings.HasPrefix(l, "✓ Agree") || len([]rune(l)) > 80 {
			t.Fatalf("%d %q", len([]rune(l)), l)
		}
	}
	if l := AgreeLabel(ClaimDNF, "Nate", "Tyra", "Tyra", true); l != "✓ Agree with Tyra: didn't finish" {
		t.Fatal(l)
	}
}

// Batch 36 (A4): "(new)" on the leaderboard (and its legend) and the profile's Provisional line become the game's
// NEW icon when it is uploaded; without it the words stay.
func TestBatch36NewMark(t *testing.T) {
	d := BoardData{Board: []*PlayerRating{{DiscordID: "p1", Rating: 1500, Rated: 3, Opponents: 3}, {DiscordID: "p2", Rating: 1490, Rated: 20, Opponents: 5}},
		Names: map[string]string{"p1": "Nate", "p2": "Tyra"}, Days: 30}
	s := BoardText(d, BoardQuery{Sort: SortRating, Page: 1}, "")
	// Batch 43 (owner): no NEW tag or legend on the leaderboard; the profile keeps its line and icon.
	if !strings.Contains(s, "1. Nate · 1500 · 0–0–0\n") || strings.Contains(s, "(new)") || strings.Contains(s, "not yet rated") {
		t.Fatal(s)
	}
	c := ProfileCard{Name: "Nate", Level: 1, PlaytimeOK: true, Rating: 1500, Rated: 3, Opponents: 3, MinN: 5} // batch 42: was Provisional
	if h := c.Headline(); !strings.Contains(h, "\nNew player: on the leaderboard after rated matches vs 5 different players (3 of 5 so far)") {
		t.Fatal(h)
	}
	setUIIcons(t, map[string]string{"ui_new": "<:ffc_ui_new:55>"})
	s = BoardText(d, BoardQuery{Sort: SortRating, Page: 1}, "")
	if !strings.Contains(s, "1. Nate · 1500 · 0–0–0\n") || strings.Contains(s, "ffc_ui_new") || strings.Contains(s, "(new)") {
		t.Fatal(s)
	}
	if h := c.Headline(); !strings.Contains(h, "\n<:ffc_ui_new:55> New player: on the leaderboard after rated matches vs 5 different players (3 of 5 so far)") {
		t.Fatal(h)
	}
}

// Batch 36 (A5): the Win, Draw and Lose banners are no inline icons any more (the result card's thumbnail instead).
func TestBatch36NoInlineBanners(t *testing.T) {
	for _, k := range uiIconKeys {
		if k == "ui_win" || k == "ui_draw" || k == "ui_lose" {
			t.Fatal(k)
		}
	}
	setUIIcons(t, map[string]string{"ui_win": "<:ffc_ui_win:1>", "ui_draw": "<:ffc_ui_draw:2>"})
	m := &Match{ID: 7, A: "111", B: "222", Rated: true, Report: Report{State: StateFinal, Outcome: sc(3, 2, 0)}}
	if s := FinalLine(m, Score{A: 3, B: 2}) + FinalLine(m, Score{A: 2, B: 2}); strings.Contains(s, "<:") {
		t.Fatal(s)
	}
}

// setBanners: only these result-card banners uploaded (key -> emoji id), for one test.
func setBanners(t *testing.T, m map[string]string) {
	t.Helper()
	uiBannerSet.Store(&m)
	t.Cleanup(func() { uiBannerSet.Store(nil) })
}

// Batch 36 (B): a final win is a card: title "#7 · rated", the result and the rating line, the Win banner as the
// thumbnail when it is uploaded and none without it; a draw uses the Draw banner; the content is the head line
// (both mentions, so the same pings); open, disputed, voided, expired and didn't-finish posts stay text.
func TestBatch36ResultCard(t *testing.T) {
	m := &Match{ID: 7, A: "111", B: "222", StartedAt: t0, DurationS: 725, Rated: true, AfterA: 1512, AfterB: 1488, DeltaA: 12, DeltaB: -12,
		Report: Report{State: StateFinal, Outcome: sc(3, 2, 0)}}
	content, card := BattlePost(m, "Nate", "Tyra")
	if content != battleHead(m) || !strings.Contains(content, "**<@111> vs <@222>**") || strings.Contains(content, "won") || card == nil {
		t.Fatal(content, card)
	}
	if card.Title != "Rated" || card.Description != "Nate won **3–2** vs Tyra\nNate 1512 ↑12 · Tyra 1488 ↓12" || card.Thumbnail != nil {
		t.Fatalf("%q %q %v", card.Title, card.Description, card.Thumbnail)
	}
	setBanners(t, map[string]string{"card_win": "501", "card_draw": "502"})
	setUIIcons(t, map[string]string{"ui_up": "<:ffc_ui_up:61>", "ui_down": "<:ffc_ui_down:62>"})
	_, card = BattlePost(m, "Nate", "Tyra")
	if card.Thumbnail == nil || card.Thumbnail.URL != "https://cdn.discordapp.com/emojis/501.png" ||
		!strings.HasSuffix(card.Description, "\nNate 1512 <:ffc_ui_up:61>12 · Tyra 1488 <:ffc_ui_down:62>12") {
		t.Fatal(card.Thumbnail, card.Description)
	}
	// B won: B's side first.
	m.Report.Outcome, m.AfterA, m.AfterB, m.DeltaA, m.DeltaB = sc(1, 3, 1), 1490, 1510, -10, 10
	if _, card = BattlePost(m, "Nate", "**Ty**"); !strings.HasPrefix(card.Description, "\\*\\*Ty\\*\\* won **3–1** vs Nate (1 draw)\n\\*\\*Ty\\*\\* 1510 ") ||
		card.Thumbnail.URL != "https://cdn.discordapp.com/emojis/501.png" {
		t.Fatal(card.Description)
	}
	// A draw: the Draw banner.
	m.Report.Outcome, m.DeltaA, m.DeltaB = sc(2, 2, 0), 0, 0
	if _, card = BattlePost(m, "Nate", "Tyra"); card.Thumbnail == nil || card.Thumbnail.URL != "https://cdn.discordapp.com/emojis/502.png" ||
		!strings.HasPrefix(card.Description, "Nate drew **2–2** vs Tyra\n") || !strings.Contains(card.Description, "±0") {
		t.Fatal(card.Thumbnail, card.Description)
	}
	setBanners(t, map[string]string{"card_win": "501"}) // no Draw banner uploaded: no thumbnail
	if _, card = BattlePost(m, "Nate", "Tyra"); card.Thumbnail != nil {
		t.Fatal(card.Thumbnail)
	}
	// Not rated: why, in words; the modded ROM's Dispute line stays on the card.
	m.Rated, m.TID, m.TRated = false, 3, false
	m.Report.Outcome, m.Report.FinalBy, m.Report.FinalAt = sc(2, 0, 0), FinalByModded, t0
	if _, card = BattlePost(m, "Nate", "Tyra"); card.Title != "Tournament" || !strings.Contains(card.Description, "Tournament set: no rating change.") ||
		!strings.Contains(card.Description, "Select **That's wrong** by") {
		t.Fatal(card.Title, card.Description)
	}
	// Batch 55 (U20): no mentions inside the card (a name that isn't known falls back to the mention).
	m.Rated, m.TID, m.Report = true, 0, Report{State: StateFinal, Outcome: sc(3, 2, 0)}
	if _, card = BattlePost(m, "Nate", "Tyra"); strings.Contains(card.Description, "<@") {
		t.Fatal(card.Description)
	}
	if _, card = BattlePost(m, "", "Tyra"); !strings.HasPrefix(card.Description, "<@111> won **3–2** vs Tyra") {
		t.Fatal(card.Description)
	}
	// Text states: no card.
	for _, r := range []Report{{State: StatePending}, {State: StateDisputed}, {State: StateVoid}, {State: StateExpired}, {State: StateFinal, Outcome: ClaimDNF}} {
		m.Report = r
		if content, card := BattlePost(m, "Nate", "Tyra"); card != nil || content != BattleText(m) {
			t.Fatal(r.State, card)
		}
	}
	if len(postEmbeds(nil)) != 0 || postEmbeds(nil) == nil {
		t.Fatal("an edit without a card must clear the embeds")
	}
}

// Batch 36 (red team): forget_me unlinks as the player (mod=false: only while each link is still theirs), not with a
// mod's any-owner unlink.
func TestBatch36ForgetMeOwnUnlink(t *testing.T) {
	_ = captureLog(t)
	api := &b31API{profiles: `{"profiles":[` + b31Profile("1900000004", "Toto", "123456789012") + `]}`,
		fail: map[uint32]func(http.ResponseWriter){1900000004: answer(500, `{"error":"database_error"}`)}}
	b, fd := b31Bot(t, api)
	b.onInteraction(b.s, b31Prompt(testMain, member(b31Owner), "forget:"+b31Owner+":yes"))
	fd.take()
	got := api.got()
	if len(got) != 1 || got[0]["mod"] != false || got[0]["discord_id"] != b31Owner {
		t.Fatal(got)
	}
}

// rrvNow: a restore confirm button's custom id made now (batch 36: the time is part of it).
func rrvNow(id string) string { return id + ":" + strconv.FormatInt(time.Now().Unix(), 10) }

// Batch 36 (red team): the restore confirm button expires like the other confirms (15 minutes); a button from before
// the time was part of it counts as expired. Nothing reaches the game server.
func TestBatch36RestoreConfirmExpires(t *testing.T) {
	b, fd, fs := restoreTestBot(t)
	fs.answers["/api/ffc/bot/restore_review"] = answer(200, `{"ref":"R-12","request_id":13,"throwaway_profile_id":1900000001,"restored_profile_id":123456789,"friend_code":"1234-5678-9012"}`)
	mod := member(testMod, testModRole)
	old := restoreConfirmID("resolve", 12, 1900000001, testMod, time.Now().Add(-restoreConfirmTTL-time.Minute))
	for _, id := range []string{old, "rrv:resolve:12:1900000001:" + testMod} {
		b.onInteraction(b.s, button(testMain, mod, id))
		if out := sentText(fd.take()); !strings.Contains(out, "This question has expired: nothing changed.") {
			t.Fatal(id, out)
		}
		if reqs := fs.take(); len(reqs) != 0 {
			t.Fatal("an expired confirm reached the game server:", reqs)
		}
	}
	if !strings.HasPrefix(restoreConfirmID("undo", 12, 0, "42", time.Unix(1800000000, 0)), "rrv:undo:12:0:42:1800000000") {
		t.Fatal(restoreConfirmID("undo", 12, 0, "42", time.Unix(1800000000, 0)))
	}
}

// Batch 36 (red team): the link steps warn against adding a "friend code" someone else sends (a scammer's /link
// challenge links the victim's game to the scammer), and stay as long as before (7 lines).
func TestBatch36LinkStepsScamWarning(t *testing.T) {
	main := &GuildConfig{GuildID: "m", Main: true, LinksChannel: "L", BattleChannel: "B"}
	for _, announce := range []bool{true, false} {
		s := LinkStepsText(main, "Nate", "999100000123", announce)
		// Batch 53 (wording audit W4): 5 lines; the warning stays.
		if !strings.Contains(s, "\n-# Never add a link code someone else sends you: it would link your game to them.") ||
			strings.Count(s, "\n")+1 != 5 || len([]rune(s)) > 600 || !strings.Contains(s, HelpRef(HelpBattles)) || !strings.Contains(s, "Too late? Select **New code**.") {
			t.Fatalf("%d lines, %d chars:\n%s", strings.Count(s, "\n")+1, len([]rune(s)), s)
		}
	}
}
