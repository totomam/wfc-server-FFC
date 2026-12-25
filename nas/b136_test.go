package nas

import "testing"

// A console id has 43 bits.
func TestUserIDRange(t *testing.T) {
	for id, want := range map[string]string{"8796093022207": "001", "8796093022208": "103", "18446744073709551615": "103", "18446744073709551616": "103", "-1": "103", "": "103"} {
		if got := login("NAS", lockdownLoginFields(id))["returncd"]; got != want {
			t.Errorf("user id %q: %s, want %s", id, got, want)
		}
	}
}
