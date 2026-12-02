package database

import (
	"context"
	"os"
	"testing"
	"time"
	"wwfc/common"
)

// Live Postgres (FFC_TEST_PG=1, local wwfc/CHANGEME@127.0.0.1): Bounds reach the server, and a stalled statement ends
// at statement_timeout (pool) or at the caller's deadline (WithContext) instead of running on.
func TestBoundsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	cfg := common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"}
	c := StartBounded(cfg, Bounds{Statement: 500 * time.Millisecond, Lock: 300 * time.Millisecond, IdleInTx: time.Second, Connect: 2 * time.Second})
	defer c.Close()
	for name, want := range map[string]string{"statement_timeout": "500ms", "lock_timeout": "300ms", "idle_in_transaction_session_timeout": "1s"} {
		var got string
		if err := c.pool.QueryRow(c.ctx, "SHOW "+name).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	start := time.Now()
	if _, err := c.pool.Exec(c.ctx, "SELECT pg_sleep(30)"); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("pg_sleep(30) on the bounded pool: err %v after %v", err, time.Since(start))
	}

	u := Start(cfg) // unbounded (purge, API): no server-side limit, the caller's context still applies
	defer u.Close()
	var st string
	if err := u.pool.QueryRow(u.ctx, "SHOW statement_timeout").Scan(&st); err != nil || st != "0" {
		t.Fatalf("unbounded pool statement_timeout = %q (%v), want 0", st, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	w := u.WithContext(ctx)
	start = time.Now()
	if _, err := w.pool.Exec(w.ctx, "SELECT pg_sleep(30)"); err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("pg_sleep(30) with a 300 ms context: err %v after %v", err, time.Since(start))
	}
}
