package database

import "testing"

func TestGroupAlts(t *testing.T) {
	rows := []altRow{
		{userID: 1, p: AltProfile{ProfileID: 10}, ip: "198.51.100.1"},
		{userID: 1, p: AltProfile{ProfileID: 11}, ip: "198.51.100.1"},
		{userID: 2, p: AltProfile{ProfileID: 20}, ip: "198.51.100.1"},
		{userID: 3, p: AltProfile{ProfileID: 30}, ip: "203.0.113.1"},
		{userID: 3, p: AltProfile{ProfileID: 31}, ip: "203.0.113.2"},
		{userID: 3, p: AltProfile{ProfileID: 32}, ip: "203.0.113.3"},
		{userID: 4, p: AltProfile{ProfileID: 40}, ip: ""},
		{userID: 5, p: AltProfile{ProfileID: 50}, ip: ""},
	}
	gs := groupAlts(rows)
	if len(gs) != 3 {
		t.Fatalf("want 2 console groups + 1 ip group, got %+v", gs)
	}
	if gs[0].Basis != "console" || gs[0].Key != "1" || len(gs[0].Profiles) != 2 || gs[0].DistinctIPs != 1 || gs[0].SharedFirmwarePossible {
		t.Fatalf("console 1: %+v", gs[0])
	}
	if gs[1].Basis != "console" || gs[1].Key != "3" || gs[1].DistinctIPs != 3 || !gs[1].SharedFirmwarePossible {
		t.Fatalf("console 3: %+v", gs[1])
	}
	if gs[2].Basis != "ip" || gs[2].Key != "ip-1" || len(gs[2].Profiles) != 3 {
		t.Fatalf("ip group: %+v", gs[2])
	}
	// empty IPs never form a group, and the address itself is never a key
	for _, g := range gs {
		if g.Key == "198.51.100.1" {
			t.Fatal("IP leaked as group key")
		}
	}
}
