package nas

import "testing"

func TestAllowedGames(t *testing.T) {
	defer SetAllowedGameCodes("")
	SetAllowedGameCodes("")
	if !gameAllowed([]byte("RMCE")) {
		t.Fatal("empty list must allow every game")
	}
	SetAllowedGameCodes(" vde ,ABC")
	for g, want := range map[string]bool{"VDEE": true, "VDEJ": true, "vdep": true, "RMCE": false, "": false, "AB": false, "ABCD": true} {
		if gameAllowed([]byte(g)) != want {
			t.Error(g, "want", want)
		}
	}
	SetAllowedGameCodes("VDE")
	if p := login("NAS", map[string][]byte{"gamecd": []byte("RMCE")}); p["returncd"] != "103" {
		t.Fatal("other game must be refused at login:", p)
	}
}
