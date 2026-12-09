package database

import (
	"errors"
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1; address from FFC_TEST_PG_ADDR, default 127.0.0.1, user wwfc/CHANGEME, database wwfc):
// Discord link start/complete/unlink, the move through a self-service restore and its undo, battles and playtime.
func TestFFCPlayPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := os.Getenv("FFC_TEST_PG_ADDR")
	if addr == "" {
		addr = "127.0.0.1"
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()

	const pidA, pidB = 900000301, 900000302
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_discord_links WHERE profile_id BETWEEN 900000301 AND 900000309 OR profile_id BETWEEN 600000301 AND 600000309`) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_discord_link_requests WHERE discord_id IN ('111','222')`)                                                      //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid BETWEEN 900000301 AND 900000309`)                                                       //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_playtime_daily WHERE profile_id BETWEEN 900000301 AND 900000309`)                                              //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id BETWEEN 900000301 AND 900000309`)                                        //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id BETWEEN 900000301 AND 900000309 OR profile_id BETWEEN 600000301 AND 600000309`)             //nolint:errcheck
	}
	clean()
	defer clean()
	for i, pid := range []int64{pidA, pidB} {
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at)
			VALUES ($1, $2, 'VDEEJ', '', '', '', $3, now())`, pid, 8800000+i, []string{"Tyra", "Dino"}[i]); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	fcA := common.CalcFriendCodeString(pidA, "VDEE")

	// Bad inputs.
	if _, err := db.StartDiscordLink("111", "0000-0000-0001", now); !errors.Is(err, ErrLinkBadFriendCode) && !errors.Is(err, ErrLinkUnknownProfile) {
		t.Fatal("bad code:", err)
	}
	if _, err := db.StartDiscordLink("abc", fcA, now); !errors.Is(err, ErrBadDiscordID) {
		t.Fatal("bad discord id:", err)
	}
	wrongCheck := []byte(fcA)
	if wrongCheck[0] == '9' {
		wrongCheck[0] = '8'
	} else {
		wrongCheck[0]++
	}
	if _, err := db.StartDiscordLink("111", string(wrongCheck), now); err == nil {
		t.Fatal("wrong checksum accepted")
	}

	// Start, complete with the wrong challenge (ignored), then the right one.
	ls, err := db.StartDiscordLink("111", fcA, now)
	if err != nil || ls.ProfileID != pidA || ls.Name != "Tyra" || ls.ChallengeCode == "" {
		t.Fatal(ls, err)
	}
	chPID, ok := common.FriendCodePID(ls.ChallengeCode, "VDEE")
	if !ok || !IsChallengePID(chPID) {
		t.Fatal("challenge code does not decode to a challenge pid:", ls.ChallengeCode, chPID)
	}
	if linked, _, err := db.CompleteDiscordLink(pidA, chPID+1, "DS", now); err != nil || linked {
		t.Fatal("wrong challenge linked", linked, err)
	}
	if linked, _, err := db.CompleteDiscordLink(pidB, chPID, "DS", now); err != nil || linked {
		t.Fatal("other profile linked", linked, err)
	}
	if st, _ := db.DiscordLinkRequest(ls.RequestID, now); st.State != "pending" {
		t.Fatal(st)
	}
	linked, did, err := db.CompleteDiscordLink(pidA, chPID, "melonDS", now.Add(time.Minute))
	if err != nil || !linked || did != "111" {
		t.Fatal(linked, did, err)
	}
	if st, _ := db.DiscordLinkRequest(ls.RequestID, now); st.State != "linked" {
		t.Fatal(st)
	}
	// Login sync repeats the addbuddy: nothing happens.
	if linked, _, err := db.CompleteDiscordLink(pidA, chPID, "DS", now.Add(2*time.Minute)); err != nil || linked {
		t.Fatal("repeat", linked, err)
	}
	// Same account again / other account.
	if _, err := db.StartDiscordLink("111", fcA, now); !errors.Is(err, ErrLinkAlreadyLinked) {
		t.Fatal(err)
	}
	if _, err := db.StartDiscordLink("222", fcA, now); !errors.Is(err, ErrLinkOtherAccount) {
		t.Fatal(err)
	}
	// Expired challenge.
	fcB := common.CalcFriendCodeString(pidB, "VDEE")
	lsB, err := db.StartDiscordLink("111", fcB, now)
	if err != nil {
		t.Fatal(err)
	}
	chB, _ := common.FriendCodePID(lsB.ChallengeCode, "VDEE")
	if chB == chPID {
		t.Fatal("challenge id reused")
	}
	if linked, _, _ := db.CompleteDiscordLink(pidB, chB, "DS", now.Add(16*time.Minute)); linked {
		t.Fatal("expired challenge linked")
	}
	if st, _ := db.DiscordLinkRequest(lsB.RequestID, now.Add(16*time.Minute)); st.State != "expired" {
		t.Fatal(st)
	}
	// Too many open requests.
	for i := 0; i < 2; i++ {
		db.StartDiscordLink("111", fcB, now) //nolint:errcheck
	}
	if _, err := db.StartDiscordLink("111", fcB, now); !errors.Is(err, ErrLinkTooManyRequests) {
		t.Fatal("open request cap:", err)
	}
	ps, err := db.DiscordProfiles("111")
	if err != nil || len(ps) != 1 || ps[0].ProfileID != pidA || ps[0].Device != "melonDS" || ps[0].FriendCode != fcA {
		t.Fatal(ps, err)
	}

	// Battles and playtime.
	r1 := 1
	at := now.Add(-20 * time.Minute)
	end := now.Add(-5 * time.Minute)
	if _, err := db.InsertBattle(Battle{HostPID: pidA, GuestPID: pidB, MType: 3, ReservedAt: at, NatnegResult: &r1, NatnegAt: &at, Connected: true, EndedAt: &end, EndReason: "left_match"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InsertBattle(Battle{HostPID: pidA, GuestPID: pidB, MType: 3, ReservedAt: at, EndedAt: &end, EndReason: "natneg_failed"}); err != nil {
		t.Fatal(err)
	}
	bs, err := db.BattlesSince(0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var mine []BotBattle
	for _, b := range bs {
		if b.HostPID == pidA {
			mine = append(mine, b)
		}
	}
	if len(mine) != 1 || mine[0].HostDiscord != "111" || mine[0].GuestDiscord != "" || mine[0].DurationS != 900 || mine[0].GuestName != "Dino" {
		t.Fatalf("%+v", mine)
	}
	if mine[0].HostBanned || mine[0].GuestBanned {
		t.Fatalf("not banned yet: %+v", mine[0])
	}
	// Bans: an active ban shows on the profile, the battle and the banned list; an expired one doesn't.
	if ps, _ := db.DiscordProfiles("111"); len(ps) != 1 || ps[0].Banned || ps[0].IGN != "Tyra" || ps[0].LBName != "" {
		t.Fatalf("%+v", ps)
	}
	db.pool.Exec(db.ctx, `UPDATE users SET has_ban = true, ban_expires = (now() AT TIME ZONE 'UTC') + interval '1 day' WHERE profile_id = $1`, pidA) //nolint:errcheck
	if ps, _ := db.DiscordProfiles("111"); len(ps) != 1 || !ps[0].Banned {
		t.Fatalf("ban not shown: %+v", ps)
	}
	if bl, err := db.BannedLinks(); err != nil || len(bl) != 1 || bl[0].DiscordID != "111" || bl[0].ProfileID != pidA {
		t.Fatalf("%+v %v", bl, err)
	}
	if bs, _ := db.BattlesSince(0, 500); func() bool {
		for _, b := range bs {
			if b.HostPID == pidA && b.HostBanned {
				return false
			}
		}
		return true
	}() {
		t.Fatal("battle host not marked banned")
	}
	db.pool.Exec(db.ctx, `UPDATE users SET ban_expires = (now() AT TIME ZONE 'UTC') - interval '1 minute' WHERE profile_id = $1`, pidA) //nolint:errcheck
	if bl, _ := db.BannedLinks(); len(bl) != 0 {
		t.Fatalf("expired ban listed: %+v", bl)
	}
	db.pool.Exec(db.ctx, `UPDATE users SET has_ban = false, ban_expires = NULL WHERE profile_id = $1`, pidA) //nolint:errcheck
	// Transfer moves every link of an account; bad ids are refused.
	if n, err := db.TransferDiscord("111", "444"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if ps, _ := db.DiscordProfiles("444"); len(ps) != 1 || ps[0].ProfileID != pidA {
		t.Fatalf("%+v", ps)
	}
	if n, err := db.TransferDiscord("444", "111"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := db.TransferDiscord("111", "111"); !errors.Is(err, ErrBadDiscordID) {
		t.Fatal("self transfer:", err)
	}
	// Confirmed modded results of the pair, either order, in the window; single/abandon rows are left out.
	db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a BETWEEN 900000301 AND 900000309`) //nolint:errcheck
	ins := func(a, b, w int64, draw bool, status, source string, ago time.Duration) {
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO match_results (pid_a, pid_b, winner_pid, draw, team_a, team_b, status, source, created_at)
			VALUES ($1, $2, NULLIF($3, 0), $4, '[]', '[]', $5, $6, $7)`, a, b, w, draw, status, source, now.Add(-ago)); err != nil {
			t.Fatal(err)
		}
	}
	ins(pidA, pidB, pidA, false, "confirmed", "", 15*time.Minute)
	ins(pidB, pidA, pidB, false, "confirmed", "", 10*time.Minute)
	ins(pidA, pidB, 0, true, "confirmed", "", 8*time.Minute)
	ins(pidA, pidB, pidA, false, "single", "", 7*time.Minute)
	ins(pidA, pidB, pidA, false, "confirmed", "abandon", 6*time.Minute)
	ins(pidA, pidB, pidA, false, "confirmed", "", 2*time.Hour) // outside the window
	rs, err := db.ConfirmedResults(pidB, pidA, at, end)
	if err != nil || len(rs) != 3 || rs[0].WinnerPID != pidA || rs[1].WinnerPID != pidB || !rs[2].Draw || rs[2].WinnerPID != 0 {
		t.Fatalf("%+v %v", rs, err)
	}
	db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a BETWEEN 900000301 AND 900000309`) //nolint:errcheck

	today := common.CurrentServerDay().Date(now) // rows are keyed by server day (ffcplay passes these dates)
	if err := db.AddPlaytime(pidA, today, 100, 80, 10, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.AddPlaytime(pidA, today, 50, 50, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.AddPlaytime(pidA, today.AddDate(0, 0, -10), 1000, 1000, 0, 0); err != nil {
		t.Fatal(err)
	}
	pt, err := db.PlaytimeForDiscord("111", now)
	if err != nil || pt.All.ActiveS != 1150 || pt.Week.ActiveS != 150 || pt.Today.MatchS != 130 || len(pt.Days) != 2 {
		t.Fatalf("%+v %v", pt, err)
	}
	// "today" is the server day: on the spring-forward Sunday 2027-03-14 the day turns at 10:00 UTC (06:00 EDT).
	sat, sun := time.Date(2027, 3, 13, 0, 0, 0, 0, time.UTC), time.Date(2027, 3, 14, 0, 0, 0, 0, time.UTC)
	db.AddPlaytime(pidA, sat, 7, 7, 0, 0)   //nolint:errcheck
	db.AddPlaytime(pidA, sun, 11, 11, 0, 0) //nolint:errcheck
	if pt, _ := db.PlaytimeForDiscord("111", time.Date(2027, 3, 14, 9, 59, 0, 0, time.UTC)); pt.Today.ActiveS != 7 {
		t.Fatalf("before the reset: %+v", pt.Today)
	}
	if pt, _ := db.PlaytimeForDiscord("111", time.Date(2027, 3, 14, 10, 0, 0, 0, time.UTC)); pt.Today.ActiveS != 11 || pt.Week.ActiveS != 18 {
		t.Fatalf("after the reset: %+v %+v", pt.Today, pt.Week)
	}
	db.pool.Exec(db.ctx, `DELETE FROM ffc_playtime_daily WHERE profile_id = $1 AND day >= '2027-01-01'`, pidA) //nolint:errcheck

	// Unlink: only the owner, or a moderator.
	if ok, _ := db.UnlinkDiscord(pidA, "222"); ok {
		t.Fatal("other account unlinked")
	}
	if ok, _ := db.UnlinkDiscord(pidA, ""); !ok {
		t.Fatal("mod unlink failed")
	}
}

// A link on a fresh profile follows a self-service restore to the old id, and back on undo.
func TestFFCDiscordLinkFollowsRestorePostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	addr := os.Getenv("FFC_TEST_PG_ADDR")
	if addr == "" {
		addr = "127.0.0.1"
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: addr, DatabaseName: "wwfc"})
	defer db.Close()
	db.UpdateTables()
	const newPID, oldPID = 900000305, 600000305
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_discord_links WHERE profile_id IN (900000305, 600000305)`) //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id = 900000305`)        //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id IN (900000305, 600000305)`)             //nolint:errcheck
	}
	clean()
	defer clean()
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at)
		VALUES ($1, 8800099, 'VDEEJ', '', '', '', 'Restoreme', now())`, newPID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO ffc_discord_links (profile_id, discord_id) VALUES ($1, '333')`, newPID); err != nil {
		t.Fatal(err)
	}
	res, err := db.SelfServiceRestore("Restoreme", time.Now().Add(-time.Hour), common.CalcFriendCodeString(oldPID, "VDEE"), "127.0.0.1")
	if err != nil || !res.Success {
		t.Fatalf("%+v %v", res, err)
	}
	var owner string
	if err := db.pool.QueryRow(db.ctx, `SELECT discord_id FROM ffc_discord_links WHERE profile_id = $1`, oldPID).Scan(&owner); err != nil || owner != "333" {
		t.Fatal("link did not follow the restore:", owner, err)
	}
	var reqID int64
	if err := db.pool.QueryRow(db.ctx, `SELECT id FROM ffc_restore_requests WHERE new_profile_id = $1 AND status = 'success'`, newPID).Scan(&reqID); err != nil {
		t.Fatal(err)
	}
	res.RequestID = reqID
	// Undo needs force now (the restored profile has a link = activity), and moves it back.
	if _, _, err := db.UndoRestore(res.RequestID, false); !errors.Is(err, ErrRestoreHasActivity) {
		t.Fatal("undo without force:", err)
	}
	if _, _, err := db.UndoRestore(res.RequestID, true); err != nil {
		t.Fatal(err)
	}
	if err := db.pool.QueryRow(db.ctx, `SELECT discord_id FROM ffc_discord_links WHERE profile_id = $1`, newPID).Scan(&owner); err != nil || owner != "333" {
		t.Fatal("link did not follow the undo:", owner, err)
	}
}
