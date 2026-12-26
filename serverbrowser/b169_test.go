package serverbrowser

import (
	"testing"

	"wwfc/ffcmatch"
)

// A search in somebody else's name is not held.
func TestB169SearchInAnotherName(t *testing.T) {
	c := ffcmatch.Default
	c.HoldEmptyMs = 5000
	ffcmatch.SetConfigForTest(c)
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	oldFits, oldServers := searcherFits, sessionServers
	defer func() { searcherFits, sessionServers = oldFits, oldServers }()
	sessionServers = func() []map[string]string { return nil }
	q := "dwc_mver = 90 and dwc_pid != 600000169 and maxplayers = 1 and numplayers < 1 and dwc_mtype = 0 and dwc_suspend = 0 and dwc_hoststate = 2 and (M2NITROdwcKey = 'matching_finalrom' and ConnectType = 'Anybody')"
	if _, ok := ffcmatch.SearcherPid(q); !ok {
		t.Fatal("not a search")
	}
	for _, own := range []bool{true, false} {
		searcherFits = func(address, pid string) bool { return own && address == "192.0.2.1:5" && pid == "600000169" }
		_, h := ffcPrepareFor("test", "192.0.2.1:5", q)
		if (h != nil) != own {
			t.Errorf("own %v: held %v", own, h != nil)
		}
		if h != nil {
			h.finish()
		}
	}
}
