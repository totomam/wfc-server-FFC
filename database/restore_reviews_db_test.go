package database

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1; address from FFC_TEST_PG_ADDR, default 127.0.0.1): batch 12 audit item A, an
// ambiguous self-service restore becomes a mod review - one R-code per name + friend code across retries, new
// candidates join it, typos and floods don't reach it, and a mod's pick runs the full restore rules.
func TestRestoreReviewPostgres(t *testing.T) {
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
	if err := db.CreateMatchResultsTable(); err != nil {
		t.Fatal(err)
	}

	const (
		pidA1, pidA2, pidA3 = 900000501, 900000502, 900000503
		uidA1, uidA2, uidA3 = 7700501, 7700502, 7700503
		target              = 123450501 // the old profile id the player's friend code decodes to
		name                = "RevName"
	)
	pids := []uint32{pidA1, pidA2, pidA3, target}
	clean := func() {
		db.pool.Exec(db.ctx, `DELETE FROM ffc_restore_requests WHERE ingame_name = $1`, name)   //nolint:errcheck
		db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, pidA3) //nolint:errcheck
		for _, p := range pids {
			db.pool.Exec(db.ctx, `DELETE FROM users WHERE profile_id = $1`, p)                       //nolint:errcheck
			db.pool.Exec(db.ctx, `DELETE FROM ffc_playtime_daily WHERE profile_id = $1`, p)          //nolint:errcheck
			db.pool.Exec(db.ctx, `DELETE FROM ffc_battles WHERE host_pid = $1 OR guest_pid = $1`, p) //nolint:errcheck
		}
	}
	clean()
	defer clean()

	insertUser := func(pid uint32, uid uint64) {
		t.Helper()
		if _, err := db.pool.Exec(db.ctx, `INSERT INTO users (profile_id, user_id, gsbrcd, password, email, unique_nick, last_ingamesn, created_at)
			VALUES ($1, $2, 'VDEE', '', '', '', $3, now())`, pid, uid, name); err != nil {
			t.Fatal(err)
		}
	}
	rowsOf := func(ref int64) (n int) {
		t.Helper()
		if err := db.pool.QueryRow(db.ctx, `SELECT count(*) FROM ffc_restore_requests WHERE review_ref = $1`, ref).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	since := time.Now().Add(-time.Hour)
	fc := common.CalcFriendCodeString(target, "VDEE") // 1234-5678-9012 form

	insertUser(pidA1, uidA1)
	insertUser(pidA2, uidA2)

	// Two identical first attempts at once: the candidate row locks queue them, so both get the same review.
	var wg sync.WaitGroup
	first := make([]SelfServiceRestoreResult, 2)
	errs := make([]error, 2)
	for i := range first {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			first[i], errs[i] = db.SelfServiceRestore(name, since, fc, "203.0.113.20")
		}(i)
	}
	wg.Wait()
	for i := range first {
		if errs[i] != nil || !first[i].PendingReview || first[i].Reason != "ambiguous_profile" || first[i].Candidates != 2 {
			t.Fatalf("attempt %d: %+v %v", i, first[i], errs[i])
		}
	}
	ref := first[0].RequestID
	if ref == 0 || first[1].RequestID != ref || first[0].NewReview == first[1].NewReview || rowsOf(ref) != 2 {
		t.Fatalf("concurrent attempts: %+v %+v, rows %d", first[0], first[1], rowsOf(ref))
	}

	// A retry typed without dashes is the same review: same R-code, no new rows.
	digits := fc[0:4] + fc[5:9] + fc[10:]
	if r, err := db.SelfServiceRestore(name, since, digits, ""); err != nil || r.RequestID != ref || r.NewReview || rowsOf(ref) != 2 {
		t.Fatalf("retry: %+v %v rows %d", r, err, rowsOf(ref))
	}

	// A third same-named profile appears: the next retry adds it to the same review.
	insertUser(pidA3, uidA3)
	if r, err := db.SelfServiceRestore(name, since, fc, ""); err != nil || r.RequestID != ref || r.Candidates != 3 || rowsOf(ref) != 3 {
		t.Fatalf("new candidate: %+v %v rows %d", r, err, rowsOf(ref))
	}

	// A friend code that fails the checksum for every candidate is the player's to fix, not a review.
	if r, err := db.SelfServiceRestore(name, since, "0000-0000-0001", ""); err != nil || r.Reason != "invalid_friend_code" || r.PendingReview || r.RequestID == 0 {
		t.Fatalf("bad code: %+v %v", r, err)
	}

	// Other valid codes open their own reviews, up to maxOpenReviewsPerName per name; then the old rejection.
	var others []int64
	for i := uint32(1); i < maxOpenReviewsPerName; i++ {
		r, err := db.SelfServiceRestore(name, since, common.CalcFriendCodeString(target+i, "VDEE"), "")
		if err != nil || !r.PendingReview || !r.NewReview || r.RequestID == ref {
			t.Fatalf("other code %d: %+v %v", i, r, err)
		}
		others = append(others, r.RequestID)
	}
	r, err := db.SelfServiceRestore(name, since, common.CalcFriendCodeString(target+100, "VDEE"), "")
	if err != nil || r.PendingReview || r.Reason != "ambiguous_review_limit" || r.RequestID == 0 {
		t.Fatalf("review limit: %+v %v", r, err)
	}

	// The queue: newest first, with candidates and their profile creation time.
	reviews, err := db.ListRestoreReviews(50)
	if err != nil {
		t.Fatal(err)
	}
	var mine *RestoreReview
	for i := range reviews {
		if reviews[i].Ref == ref {
			mine = &reviews[i]
		}
	}
	if mine == nil || mine.InGameName != name || mine.FriendCode != fc || len(mine.Candidates) != 3 {
		t.Fatalf("review %d not listed right: %+v", ref, mine)
	}
	for _, c := range mine.Candidates {
		if c.ProfileCreatedAt == nil {
			t.Fatalf("candidate %d has no profile creation time", c.ThrowawayProfileID)
		}
	}

	// Batch 13: the candidate details a mod decides with (name, first/last day seen, played, battle sessions), and
	// never the IP the attempts came from.
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO ffc_playtime_daily (profile_id, day, active_s) VALUES ($1, '2026-12-08', 60), ($1, '2026-12-10', 60)`, pidA1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO ffc_battles (host_pid, guest_pid, mtype, reserved_at, connected) VALUES ($1, 999, 0, now(), true), ($1, 999, 0, now(), false)`, pidA1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`, 999, pidA3); err != nil {
		t.Fatal(err)
	}
	reviews, err = db.ListRestoreReviews(50)
	if err != nil {
		t.Fatal(err)
	}
	for _, rv := range reviews {
		if rv.Ref != ref {
			continue
		}
		for _, c := range rv.Candidates {
			if c.InGameName == nil || *c.InGameName != name {
				t.Fatalf("candidate %d name: %v", c.ThrowawayProfileID, c.InGameName)
			}
			switch c.ThrowawayProfileID {
			case pidA1:
				if c.FirstSeenDay == nil || c.LastSeenDay == nil || c.FirstSeenDay.Format("2006-01-02") != "2026-12-08" ||
					c.LastSeenDay.Format("2006-01-02") != "2026-12-10" || c.HasPlayed || c.BattleSessions != 1 {
					t.Fatalf("candidate A1: %+v", c)
				}
			case pidA3:
				if !c.HasPlayed || c.FirstSeenDay != nil || c.BattleSessions != 0 {
					t.Fatalf("candidate A3: %+v", c)
				}
			}
		}
	}
	if b, err := json.Marshal(reviews); err != nil || strings.Contains(string(b), "203.0.113.20") {
		t.Fatalf("the review list carries the attempts' IP: %v %s", err, b)
	}
	if _, err := db.pool.Exec(db.ctx, `DELETE FROM match_results WHERE pid_a = $1 OR pid_b = $1`, pidA3); err != nil {
		t.Fatal(err)
	}

	// Nothing to undo before a pick.
	if _, err := db.ReviewRestoreRequestID(ref); !errors.Is(err, ErrRestoreReviewNotResolved) {
		t.Fatalf("undo lookup of a pending review: %v", err)
	}
	if _, err := db.ReviewRestoreRequestID(99999999999); !errors.Is(err, ErrRestoreReviewNotFound) {
		t.Fatalf("undo lookup of an unknown review: %v", err)
	}

	// Picks the mod can't make: not a candidate; a candidate that has played since.
	if _, err := db.ResolveRestoreReview(ref, 12345); !errors.Is(err, ErrRestoreReviewNotCandidate) {
		t.Fatalf("not a candidate: %v", err)
	}
	if _, err := db.ResolveRestoreReview(99999999999, pidA1); !errors.Is(err, ErrRestoreReviewNotFound) {
		t.Fatalf("unknown review: %v", err)
	}
	if _, err := db.pool.Exec(db.ctx, `INSERT INTO match_results (pid_a, pid_b, team_a, team_b) VALUES ($1, $2, '{}', '{}')`, pidA3, 999); err != nil {
		t.Fatal(err)
	}
	if r, err := db.ResolveRestoreReview(ref, pidA3); err != nil || r.Success || r.Reason != "candidate_has_played" {
		t.Fatalf("played candidate: %+v %v", r, err)
	}

	// The real pick: A2 gets the old friend code, its row is the success row, the others are closed.
	res, err := db.ResolveRestoreReview(ref, pidA2)
	if err != nil || !res.Success || res.OldProfileID != target || res.NewProfileID != pidA2 || res.RequestID == 0 {
		t.Fatalf("resolve: %+v %v", res, err)
	}
	var uid uint64
	if err := db.pool.QueryRow(db.ctx, `SELECT user_id FROM users WHERE profile_id = $1`, target).Scan(&uid); err != nil || uid != uidA2 {
		t.Fatalf("restored profile: user %d %v, want %d", uid, err, uidA2)
	}
	statuses, err := db.pool.Query(db.ctx, `SELECT id, new_profile_id, old_profile_id, status, reason, reviewed_at IS NOT NULL FROM ffc_restore_requests
		WHERE review_ref = $1`, ref)
	if err != nil {
		t.Fatal(err)
	}
	for statuses.Next() {
		var id, newPID, oldPID int64
		var status, reason string
		var reviewed bool
		if err := statuses.Scan(&id, &newPID, &oldPID, &status, &reason, &reviewed); err != nil {
			t.Fatal(err)
		}
		chosen := newPID == pidA2
		if !reviewed || (chosen && (status != "success" || oldPID != target || id != res.RequestID)) ||
			(!chosen && (status != "review_closed" || reason != "review_not_chosen")) {
			t.Fatalf("row %d (%d): status %q reason %q old %d reviewed %v", id, newPID, status, reason, oldPID, reviewed)
		}
	}
	statuses.Close()

	if _, err := db.ResolveRestoreReview(ref, pidA1); !errors.Is(err, ErrRestoreReviewClosed) {
		t.Fatalf("resolve twice: %v", err)
	}
	if _, err := db.DismissRestoreReview(ref); !errors.Is(err, ErrRestoreReviewClosed) {
		t.Fatalf("dismiss resolved: %v", err)
	}
	if _, err := db.DismissRestoreReview(99999999999); !errors.Is(err, ErrRestoreReviewNotFound) {
		t.Fatalf("dismiss unknown: %v", err)
	}

	// A review-resolved restore is undone like any other; the bot finds its row by the R-code.
	if id, err := db.ReviewRestoreRequestID(ref); err != nil || id != res.RequestID {
		t.Fatalf("undo lookup: %d %v, want %d", id, err, res.RequestID)
	}
	if oldPID, newPID, err := db.UndoRestore(res.RequestID, false); err != nil || oldPID != target || newPID != pidA2 {
		t.Fatalf("undo: %d %d %v", oldPID, newPID, err)
	}

	// Dismiss the other open reviews: every row closed, and the name has room for a new review again.
	for _, o := range others {
		if n, err := db.DismissRestoreReview(o); err != nil || n != 3 {
			t.Fatalf("dismiss %d: %d %v", o, n, err)
		}
		if _, err := db.ReviewRestoreRequestID(o); !errors.Is(err, ErrRestoreReviewNotResolved) {
			t.Fatalf("undo lookup of a dismissed review: %v", err)
		}
	}
	if r, err := db.SelfServiceRestore(name, since, common.CalcFriendCodeString(target+200, "VDEE"), ""); err != nil || !r.PendingReview || !r.NewReview {
		t.Fatalf("after dismissals: %+v %v", r, err)
	}
}
