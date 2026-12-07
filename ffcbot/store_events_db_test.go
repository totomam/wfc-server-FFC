package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestStoreEventsPostgres(t *testing.T) {
	url := os.Getenv("FFCBOT_TEST_PG")
	if url == "" {
		t.Skip("FFCBOT_TEST_PG not set")
	}
	ctx := context.Background()
	s, err := OpenStore(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.pool.Exec(ctx, "DELETE FROM bot_events"); err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		kind  string
		match int64
	}{{EventLinkStarted, 0}, {EventLinkDone, 0}, {EventReportPosted, 5}, {EventReportAnswered, 5}, {EventReportAnswered, 5}, {EventFinal, 5}} {
		if err := s.AddEvent(ctx, e.kind, e.match, "g1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO bot_events (at, kind) VALUES (now() - interval '8 days', 'final')`); err != nil {
		t.Fatal(err)
	}
	got, err := s.EventCounts(ctx, time.Now().Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got[EventReportAnswered] != 2 || got[EventFinal] != 1 || got[EventLinkStarted] != 1 || got[EventDisputed] != 0 {
		t.Fatal(got)
	}
	var mid *int64
	if err := s.pool.QueryRow(ctx, `SELECT match_id FROM bot_events WHERE kind = $1`, EventLinkStarted).Scan(&mid); err != nil || mid != nil {
		t.Fatal("link event has a match id", mid, err)
	}
}
