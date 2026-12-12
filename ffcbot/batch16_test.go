package main

import "testing"

// Batch 16 unit tests (the DB parts: store_batch16_db_test.go).

func TestBannedText(t *testing.T) {
	if s := BannedText(map[string]bool{"2": true, "1": true, "3": false}); s != "ban:1,2" {
		t.Fatal(s)
	}
	if ParseBanned("") != nil || ParseBanned("1,2") != nil {
		t.Fatal("unsaved list parsed")
	}
	if m := ParseBanned("ban:"); m == nil || len(m) != 0 {
		t.Fatal(m)
	}
	if m := ParseBanned("ban:1,2"); !m["1"] || !m["2"] || len(m) != 2 {
		t.Fatal(m)
	}
}
