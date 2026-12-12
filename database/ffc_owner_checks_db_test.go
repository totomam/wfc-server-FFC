package database

import (
	"errors"
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1, as TestFFCPlayPostgres): batch 14 ownership checks - restore checks (candidate of a
// pending review only; the right profile adding the right code inside the window, and the weaker login signal),
// challenge ids shared with /link, expiry, the open-check cap, sweep, the reserved range.
func TestFFCOwnerChecksPostgres(t *testing.T) {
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

	const pidA, pidB, pidC, oldPID = 900000401, 900000402, 900000403, 600000401
	const ref = 900000401 // review_ref = the lowest row id in real use; any number here
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_discord_links WHERE profile_id BETWEEN 900000401 AND 900000409`)                                   //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_discord_link_requests WHERE discord_id IN ('411','422')`)                                          //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_owner_checks WHERE profile_id BETWEEN 900000401 AND 900000409`)                                    //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE new_profile_id BETWEEN 900000401 AND 900000409`)                            //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id BETWEEN 900000401 AND 900000409 OR profile_id BETWEEN 999000000 AND 999000009`) //nolint:errcheck
	}
	clean()
	defer clean()
	for i, pid := range []int64{pidA, pidB, pidC} {
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at)
			VALUES ($1, $2, 'VDEEJ', '', '', '', $3, now())`, pid, 8800400+i, []string{"Tyra", "Dino", "Tyra"}[i]); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	fcB := common.CalcFriendCodeString(pidB, "VDEE")

	// --- restore: candidates of a pending review only.
	typed := common.CalcFriendCodeString(oldPID, "VDEE")
	for _, pid := range []int64{pidA, pidC} {
		var uid int64
		db.pool.QueryRow(db.ctx, `SELECT user_id FROM users WHERE profile_id = $1`, pid).Scan(&uid) //nolint:errcheck
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO ffc_restore_requests (old_profile_id, new_profile_id, new_user_id, status, reason, ip, ingame_name, friend_code, review_ref)
			VALUES (0, $1, $2, 'pending_review', 'ambiguous_profile', '', 'Tyra', $3, $4)`, pid, uid, typed, ref); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.StartRestoreCheck(ref+1, pidA, "411", "4242", now); !errors.Is(err, ErrRestoreReviewNotFound) {
		t.Fatal("no review:", err)
	}
	if _, err := db.StartRestoreCheck(ref, pidB, "411", "4242", now); !errors.Is(err, ErrOwnerCheckNotCandidate) {
		t.Fatal("not a candidate:", err)
	}
	if _, err := db.StartRestoreCheck(ref, pidA, "411", "", now); !errors.Is(err, ErrBadDiscordID) {
		t.Fatal("no mod:", err)
	}
	rs, err := db.StartRestoreCheck(ref, pidA, "411", "4242", now)
	if err != nil || rs.Kind != "restore" || rs.ProfileID != pidA || rs.Name != "Tyra" || rs.ExpiresAt.Sub(now) != OwnerCheckTTL {
		t.Fatal(rs, err)
	}
	rch, ok := common.FriendCodePID(rs.ChallengeCode, "VDEE")
	if !ok || !IsChallengePID(rch) || !IsReservedProfileID(rch) {
		t.Fatal("challenge code:", rs.ChallengeCode, rch)
	}
	rsC, err := db.StartRestoreCheck(ref, pidC, "422", "4242", now)
	if err != nil {
		t.Fatal(err)
	}
	if cch, _ := common.FriendCodePID(rsC.ChallengeCode, "VDEE"); cch == rch {
		t.Fatal("challenge id reused")
	}
	// Wrong code, before the start: nothing.
	if id, _, err := db.CompleteOwnerCheckFriend(pidA, rch+1, now.Add(time.Minute)); err != nil || id != 0 {
		t.Fatal("wrong code verified:", id, err)
	}
	if id, _, _ := db.CompleteOwnerCheckFriend(pidA, rch, now.Add(-time.Minute)); id != 0 {
		t.Fatal("add before the start counted")
	}
	if o, _ := db.OwnerCheckByID(rs.CheckID, now); o.State != "pending" {
		t.Fatal(o)
	}
	// The other candidate's console connects: only its own check counts it (and it presented something else).
	if n, err := db.NoteOwnerCheckLogin(pidC, 600000999, now.Add(time.Minute)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if o, _ := db.OwnerCheckByID(rs.CheckID, now.Add(time.Minute)); o.State != "pending" || o.LoginCount != 0 {
		t.Fatal("wrong candidate's login counted:", o)
	}
	if o, _ := db.OwnerCheckByID(rsC.CheckID, now.Add(time.Minute)); o.State != "connected" || o.PresentedOld || o.LoginCount != 1 {
		t.Fatal(o)
	}
	// Candidate A's console connects twice, the second time presenting the old profile id (a 60000 retry).
	db.NoteOwnerCheckLogin(pidA, 0, now.Add(time.Minute))                             //nolint:errcheck
	if n, _ := db.NoteOwnerCheckLogin(pidA, oldPID, now.Add(2*time.Minute)); n != 1 { //nolint:errcheck
		t.Fatal(n)
	}
	o, _ := db.OwnerCheckByID(rs.CheckID, now.Add(2*time.Minute))
	if o.State != "connected" || o.LoginCount != 2 || !o.PresentedOld || o.Ref == "" || o.StartedBy != "4242" || o.DiscordID != "411" {
		t.Fatal(o)
	}
	// Candidate C adding A's code: nothing. A adding it: verified (wins over connected).
	if id, _, _ := db.CompleteOwnerCheckFriend(pidC, rch, now.Add(3*time.Minute)); id != 0 {
		t.Fatal("other candidate verified A's check")
	}
	if id, kind, err := db.CompleteOwnerCheckFriend(pidA, rch, now.Add(3*time.Minute)); err != nil || id != rs.CheckID || kind != "restore" {
		t.Fatal(id, kind, err)
	}
	if o, _ := db.OwnerCheckByID(rs.CheckID, now.Add(time.Hour)); o.State != "verified" || o.FriendAt == nil {
		t.Fatal("verified state must outlive the window:", o)
	}
	// The friend sync repeats the add: nothing more.
	if id, _, _ := db.CompleteOwnerCheckFriend(pidA, rch, now.Add(4*time.Minute)); id != 0 {
		t.Fatal("repeat")
	}
	// After the window: logins don't count any more.
	if n, _ := db.NoteOwnerCheckLogin(pidC, 0, now.Add(OwnerCheckTTL+time.Minute)); n != 0 {
		t.Fatal("login after expiry counted")
	}
	list, err := db.OwnerChecksForReviews([]int64{ref, ref + 7}, now.Add(3*time.Minute))
	if err != nil || len(list) != 2 || list[0].CheckID != rsC.CheckID || list[1].State != "verified" {
		t.Fatal(list, err)
	}
	// Expiry.
	rx, err := db.StartRestoreCheck(ref, pidC, "422", "4242", now)
	if err != nil {
		t.Fatal(err)
	}
	xch, _ := common.FriendCodePID(rx.ChallengeCode, "VDEE")
	if id, _, _ := db.CompleteOwnerCheckFriend(pidC, xch, now.Add(OwnerCheckTTL+time.Second)); id != 0 {
		t.Fatal("expired check verified")
	}
	if o, _ := db.OwnerCheckByID(rx.CheckID, now.Add(OwnerCheckTTL+time.Second)); o.State != "expired" {
		t.Fatal(o)
	}
	// At most maxOpenRestoreChecks open per review (rsC and rx are open; rs was proved and doesn't count).
	for i := 0; i < maxOpenRestoreChecks-2; i++ {
		if _, err := db.StartRestoreCheck(ref, pidC, "422", "4242", now); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := db.StartRestoreCheck(ref, pidA, "411", "4242", now); !errors.Is(err, ErrOwnerCheckTooMany) {
		t.Fatal("open check cap:", err)
	}
	// /link challenges never collide with check challenges (same range, one allocator).
	ls, err := db.StartDiscordLink("422", fcB, now)
	if err != nil {
		t.Fatal(err)
	}
	var clash bool
	if err := db.pool.QueryRow(db.ctx, `SELECT EXISTS(SELECT 1 FROM ffc_owner_checks o JOIN ffc_discord_link_requests r ON r.challenge_pid = o.challenge_pid
		WHERE r.id = $1)`, ls.RequestID).Scan(&clash); err != nil || clash {
		t.Fatal("link challenge reused a check challenge", err)
	}
	// A closed review takes no new checks.
	if _, err := db.pool.Exec(db.ctx, `UPDATE ffc_restore_requests SET status = 'review_closed' WHERE review_ref = $1`, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := db.StartRestoreCheck(ref, pidA, "411", "4242", now); !errors.Is(err, ErrOwnerCheckReviewClosed) {
		t.Fatal("closed review:", err)
	}

	// --- reserved range: nobody can become a friend bot.
	u := User{UserId: 8800499, GsbrCode: "VDEEJ", ProfileId: ChallengePIDMin + 1}
	if err := db.CreateUser(&u); !errors.Is(err, ErrReservedProfileIDRange) {
		t.Fatal("profile created in the challenge range:", err)
	}
	ua := User{UserId: 8800400, GsbrCode: "VDEEJ", ProfileId: pidA}
	if err := db.UpdateProfileID(&ua, ReservedProfileIDMin); !errors.Is(err, ErrReservedProfileIDRange) {
		t.Fatal("profile moved into the reserved range:", err)
	}

	// --- sweep: only rows older than the reuse window.
	if _, err := db.pool.Exec(db.ctx, `UPDATE ffc_owner_checks SET created_at = $2 WHERE id = $1`, rx.CheckID, now.Add(-ChallengeReuseAfter-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := db.SweepOwnerChecks(now); err != nil || n < 1 {
		t.Fatal(n, err)
	}
	if _, err := db.OwnerCheckByID(rx.CheckID, now); !errors.Is(err, ErrOwnerCheckNotFound) {
		t.Fatal("not swept:", err)
	}
	if _, err := db.OwnerCheckByID(rs.CheckID, now); err != nil {
		t.Fatal("swept too much:", err)
	}
}
