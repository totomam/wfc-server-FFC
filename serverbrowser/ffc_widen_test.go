package serverbrowser

import (
	"testing"
	"wwfc/ffcmatch"
)

// The widened first query finds a player that is still waiting (hoststate 0) and still refuses other states.
func TestWidenedFilterFindsWaitingPlayer(t *testing.T) {
	c := ffcmatch.Default
	c.WidenHostState = true
	ffcmatch.SetConfigForTest(c)
	defer ffcmatch.SetConfigForTest(ffcmatch.Default)
	host := func(pid, state string) map[string]string {
		return map[string]string{"gamename": "dental2ds", "+deviceauth": "1", "dwc_mver": "3", "dwc_pid": pid,
			"maxplayers": "2", "numplayers": "1", "dwc_mtype": "0", "dwc_hoststate": state, "dwc_suspend": "0"}
	}
	all := []map[string]string{host("2", "0"), host("3", "2"), host("4", "1")}
	f := "dwc_mver = 3 and dwc_pid != 1 and maxplayers = 2 and numplayers < 2 and dwc_mtype = 0 and dwc_hoststate = 2 and dwc_suspend = 0 and (1 = 1)"

	if got := filterServers("test", all, "dental2ds", f); len(got) != 1 {
		t.Fatalf("stock filter: %d hosts, want 1", len(got))
	}
	got := filterServers("test", all, "dental2ds", ffcmatch.WidenHostState(f))
	if len(got) != 2 || got[0]["dwc_pid"] != "2" || got[1]["dwc_pid"] != "3" {
		t.Fatalf("widened filter: %v, want pids 2 and 3", got)
	}
}
