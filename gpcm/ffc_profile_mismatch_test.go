package gpcm

import (
	"errors"
	"testing"
	"wwfc/database"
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
