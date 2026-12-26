package qr2

import (
	"testing"
	"time"
)

// Regression guard for the widened QR2 challenge window: an audit found 9
// of 53 removed sessions were dropped at exactly the old 5s mark, i.e. real
// clients that would have answered given a bit more time.
func TestChallengeWindowIsAboutFifteenSeconds(t *testing.T) {
	total := time.Duration(challengeQuick+3*(challengeRetryCount-challengeQuick)) * challengeRetryInterval

	const want = 15 * time.Second
	const tolerance = 2 * time.Second

	if diff := total - want; diff < -tolerance || diff > tolerance {
		t.Fatalf("challenge window is %v, want about %v (+/- %v)", total, want, tolerance)
	}
}
