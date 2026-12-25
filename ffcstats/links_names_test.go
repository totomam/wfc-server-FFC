package ffcstats

import "testing"

// Batch 37 (red team S4): names stored before the fix are cleaned on every stats view, with or without links.
func TestApplyLinksCleansStoredNames(t *testing.T) {
	old := Names
	defer func() { Names = old }()
	Names = nil
	ms := []Match{{PidA: 1, PidB: 2, NameA: "Ok", NameB: "\u202eSCAM\x07"}}
	if got := ApplyLinks(ms, nil); got[0].NameB != "SCAM" || got[0].NameA != "Ok" || ms[0].NameB != "\u202eSCAM\x07" {
		t.Fatalf("%+v (input %+v)", got, ms)
	}
	if got := ApplyLinks(ms, map[uint32]uint32{9: 1}); got[0].NameB != "SCAM" {
		t.Fatalf("with links: %+v", got)
	}
}
