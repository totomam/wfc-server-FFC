package database

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live Postgres (FFC_TEST_PG=1): queries with a storage filter leave no prepared statements behind; the one without a
// filter is kept as before. Both find the same records.
func TestSakeFiltersKeepNoStatementsPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	db := startRestoreTestDB(t)
	defer db.Close()
	const game, table, owner = 3026, "b134_test", 1900000934
	ctx := context.Background()
	clean := func() {
		_, _ = db.pool.Exec(ctx, `DELETE FROM sake_records WHERE game_id = $1 AND table_id = $2`, game, table)
	}
	clean()
	defer clean()
	for i := 1; i <= 3; i++ {
		fields, err := json.Marshal(map[string]SakeField{"level": {Type: SakeFieldTypeInt, Value: strconv.Itoa(i)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO sake_records (game_id, table_id, record_id, owner_id, fields, create_time, update_time)
			VALUES ($1, $2, $3, $4, $5, now(), now())`, game, table, 934000+i, owner,
			fields); err != nil {
			t.Fatal(err)
		}
	}
	statements := func() (n int) {
		for _, c := range db.pool.AcquireAllIdle(ctx) {
			func(c *pgxpool.Conn) {
				defer c.Release()
				var k int
				if err := c.QueryRow(ctx, `SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE '%sake_records%'`).Scan(&k); err != nil {
					t.Fatal(err)
				}
				n += k
			}(c)
		}
		return n
	}
	before := statements()
	for i := 0; i < 50; i++ {
		recs, err := db.GetSakeRecords(game, nil, table, nil, nil, "level >= 2 and level != "+strconv.Itoa(1000+i))
		if err != nil || len(recs) != 2 {
			t.Fatalf("filter %d: %d records, %v", i, len(recs), err)
		}
	}
	if n := statements(); n != before {
		t.Errorf("50 different filters left %d prepared statements", n-before)
	}
	if recs, err := db.GetSakeRecords(game, []int32{owner}, table, nil, nil, ""); err != nil || len(recs) != 3 {
		t.Errorf("without a filter: %d records, %v", len(recs), err)
	}
	// Batch 176: oldest first; over the cap the newest.
	// The record ids of the game are random: here the newest record has the lowest one.
	if _, err := db.pool.Exec(ctx, `UPDATE sake_records SET create_time = now() - (record_id - 934000) * interval '1 hour' WHERE game_id = $1 AND table_id = $2`, game, table); err != nil {
		t.Fatal(err)
	}
	all, _ := db.GetSakeRecords(game, nil, table, nil, nil, "")
	defer func(n int) { maxSakeRows = n }(maxSakeRows)
	maxSakeRows = 2
	if recs, err := db.GetSakeRecords(game, nil, table, nil, nil, ""); err != nil || len(all) != 3 || all[0].RecordId != 934003 ||
		len(recs) != 2 || recs[0].RecordId != 934002 || recs[1].RecordId != 934001 {
		t.Errorf("capped: %v of %v, %v", recs, all, err)
	}
}
