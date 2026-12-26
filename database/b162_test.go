package database

import (
	"context"
	"os"
	"testing"
	"time"

	"wwfc/common"
)

// A step that fails at the start because of a lock is tried again.
func TestB162SchemaTriesAgain(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := StartBounded(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"},
		Bounds{Lock: 300 * time.Millisecond})
	defer db.Close()
	db.UpdateTables()
	saved := updatePause
	updatePause = 100 * time.Millisecond
	defer func() { updatePause = saved }()
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.b162_dummy (i int)`); err != nil {
		t.Fatal(err)
	}
	defer db.pool.Exec(ctx, `DROP TABLE IF EXISTS public.b162_dummy`) //nolint:errcheck
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE public.users IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	failed := make(chan bool, 1)
	go func() { // the lock goes away after the first failure
		for i := 0; i < 600 && migrationsFailed.Load() == 0; i++ {
			time.Sleep(50 * time.Millisecond)
		}
		failed <- migrationsFailed.Load() != 0
		_ = tx.Rollback(ctx)
	}()
	db.UpdateTables()
	if !<-failed {
		t.Fatal("nothing failed: the test proves nothing")
	}
	if n := migrationsFailed.Load(); n != 0 {
		t.Fatalf("%d steps still failed at the end", n)
	}
}
