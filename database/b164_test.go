package database

import (
	"os"
	"testing"

	"wwfc/common"
)

// Every step for the users table's indexes and constraint counts as failed when it fails.
func TestB164ConstraintFailuresCount(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := Start(common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: testPGAddr(t), DatabaseName: "wwfc"})
	db.UpdateTables()
	unique := usersUserIDGsbrcdUnique.Load()
	defer usersUserIDGsbrcdUnique.Store(unique)
	if n := migrationsFailed.Load(); n != 0 {
		t.Fatalf("%d steps failed on a good database", n)
	}
	db.Close()
	db.updateUsersUserIDGsbrcdConstraint()
	if n := migrationsFailed.Swap(0); n != 5 { // four indexes and the look for the constraint
		t.Fatalf("%d failures counted, want 5", n)
	}
}
