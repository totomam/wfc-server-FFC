package connlimit

import "testing"

// TestAcquireRelease (code audit of release 2dcfbc3, tier 1 item 4): Acquire allows up to MaxPerIP concurrent
// connections per (server, IP), refuses the next one, and Release frees a slot back up. Different servers and
// different IPs each get their own independent budget.
func TestAcquireRelease(t *testing.T) {
	t.Cleanup(func() { counts = map[string]map[string]int{} })

	const server, ip = "gpcm", "1.2.3.4"

	for i := 0; i < MaxPerIP; i++ {
		if !Acquire(server, ip) {
			t.Fatalf("expected connection %d to be allowed (limit %d)", i+1, MaxPerIP)
		}
	}
	if Count(server, ip) != MaxPerIP {
		t.Fatalf("expected count %d, got %d", MaxPerIP, Count(server, ip))
	}

	if Acquire(server, ip) {
		t.Fatalf("expected the (MaxPerIP+1)th connection to be refused")
	}

	// A different IP, or a different server, has its own independent budget.
	if !Acquire(server, "5.6.7.8") {
		t.Fatal("expected a different IP to have its own budget")
	}
	if !Acquire("serverbrowser", ip) {
		t.Fatal("expected a different server to have its own budget")
	}

	// Releasing one slot makes room for exactly one more.
	Release(server, ip)
	if Count(server, ip) != MaxPerIP-1 {
		t.Fatalf("expected count %d after one release, got %d", MaxPerIP-1, Count(server, ip))
	}
	if !Acquire(server, ip) {
		t.Fatal("expected a connection to be allowed again after a release")
	}
	if Acquire(server, ip) {
		t.Fatal("expected the limit to apply again immediately")
	}
}

// TestReleaseNeverGoesNegative: releasing more than was ever acquired (a caller bug, or Release called twice for
// one Acquire) must not leave a negative count that would let through extra connections beyond MaxPerIP, nor
// leave stale empty map entries behind forever.
func TestReleaseNeverGoesNegative(t *testing.T) {
	t.Cleanup(func() { counts = map[string]map[string]int{} })

	const server, ip = "gpsp", "9.9.9.9"

	Release(server, ip) // no matching Acquire at all
	Release(server, ip)

	if got := Count(server, ip); got != 0 {
		t.Fatalf("expected count to stay at 0, got %d", got)
	}

	for i := 0; i < MaxPerIP; i++ {
		if !Acquire(server, ip) {
			t.Fatalf("expected connection %d to be allowed after over-releasing", i+1)
		}
	}
	if Acquire(server, ip) {
		t.Fatal("over-releasing must not have raised the effective limit")
	}
}

// TestReleaseForUnknownServer must not panic (no prior Acquire for that server at all).
func TestReleaseForUnknownServer(t *testing.T) {
	t.Cleanup(func() { counts = map[string]map[string]int{} })
	Release("never-seen-before", "1.1.1.1")
}
