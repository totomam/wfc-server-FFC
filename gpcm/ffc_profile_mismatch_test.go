package gpcm

import (
	"errors"
	"sync"
	"testing"
	"time"
	"wwfc/database"
	"wwfc/logging"
)

// Code audit of release 2dcfbc3, tier 3 item 8: "I can't tell how many players hit 60000" - the DB errors that
// cause it were only ever logged as a generic "DB error: <err>" line. This exercises the pure err->reason
// mapping that decides whether/what ffc_profile_id_mismatch event gets logged, without needing a real login
// attempt (and therefore a real database) to produce ErrProfileIDInUse/ErrReservedProfileIDRange.
func TestFFCProfileIDMismatchReason(t *testing.T) {
	tests := []struct {
		err        error
		wantReason string
		wantOK     bool
	}{
		{database.ErrProfileIDInUse, "in_use", true},
		{database.ErrReservedProfileIDRange, "reserved_range", true},
		{database.ErrDeviceIDMismatch, "", false},
		{errors.New("some unrelated database error"), "", false},
		{nil, "", false},
	}

	for _, tt := range tests {
		reason, ok := ffcProfileIDMismatchReason(tt.err)
		if reason != tt.wantReason || ok != tt.wantOK {
			t.Errorf("ffcProfileIDMismatchReason(%v) = (%q, %v), want (%q, %v)", tt.err, reason, ok, tt.wantReason, tt.wantOK)
		}
	}
}

// Batch 37: a login that succeeds with another profile id than the save asked for (error 60000 on the DS) logs one
// ffc_profile_id_mismatch event, reason returned_other; a login that got the id it asked for, or asked for none, logs
// nothing.
func TestFFCProfileReturnedMismatchEvent(t *testing.T) {
	var mu sync.Mutex
	var got []map[string]any
	logging.RegisterEventCallback([]string{"ffc_profile_id_mismatch"}, func(_ string, d map[string]any) {
		mu.Lock()
		got = append(got, d)
		mu.Unlock()
	})
	if !logProfileReturnedMismatch(4242, "VDEEJ", 600000123, 1900000456) {
		t.Fatal("mismatch not reported")
	}
	if logProfileReturnedMismatch(4242, "VDEEJ", 600000123, 600000123) || logProfileReturnedMismatch(4242, "VDEEJ", 0, 1900000456) {
		t.Fatal("a normal login reported")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0]["reason"] != "returned_other" || got[0]["requested_profile_id"] != uint32(600000123) ||
		got[0]["returned_profile_id"] != uint32(1900000456) {
		t.Fatalf("events %+v", got)
	}
	if _, ok := got[0]["ip_address"]; ok {
		t.Fatal("IP in the event")
	}
}
