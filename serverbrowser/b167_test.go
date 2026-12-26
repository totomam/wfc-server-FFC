package serverbrowser

import "testing"

// A search neither returns nor can ask about addresses.
func TestB167PrivateFields(t *testing.T) {
	for f, private := range map[string]bool{"publicip": true, "publicport": true, "localip0": true, "localport": true, "+gppublicip": true, " +GPpublicip": true, "PublicIP": true,
		"dwc_pid": false, "dwc_mver": false, "ConnectType": false, "M2NITROdwcKey": false} {
		if privateField(f) != private {
			t.Error(f)
		}
	}
	s := map[string]string{"gamename": "dental2ds", "dwc_pid": "4242", "publicip": "825373492", "publicport": "50123", "+gppublicip": "825373492", "+deviceauth": "1", "dwc_mver": "90", "dwc_hoststate": "2", "dwc_mtype": "0"}
	ask := func(q string) int { return len(filterServers("test", []map[string]string{s}, "dental2ds", q)) }
	if ask("dwc_mtype = 0 and dwc_pid = 4242") != 1 {
		t.Fatal("a normal search finds nothing")
	}
	for _, k := range []string{"publicip", "publicport"} {
		if a, b := ask("dwc_mtype = 0 and "+k+" > 1"), ask("dwc_mtype = 0 and "+k+" > 2000000000"); a != b {
			t.Errorf("%s can be asked about", k)
		}
	}
}
