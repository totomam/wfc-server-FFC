package nas

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// A login has a game code of four letters or digits, the save belongs to that game, and this DS game is no Wii; with the
// live list of games and with an open one.
func TestLoginFieldsFitTogether(t *testing.T) {
	saved := allowedGameCodes
	defer func() { allowedGameCodes = saved }()
	for _, c := range []struct{ game, save, unit, live, open string }{
		{"VDEE", "VDEEabcdefg", "0", "001", "001"}, {"VDEJ", "VDEJabcdefg", "0", "001", "001"}, {"VDEE", "", "0", "001", "001"},
		{"VDEE", "VDEEabcdefg", "1", "103", "103"}, {"VDEJ", "VDEJabcdefg", "1", "103", "103"}, {"vdee", "VDEEabcdefg", "1", "103", "103"},
		{"VDEE", "", "1", "103", "103"}, {"VDEE", "VDEEabcdefg", "", "103", "103"}, {"VDEE", "VDEEabcdefg", "00", "103", "103"},
		{"VDE", "VDEEabcdefg", "0", "103", "103"}, {"VDE", "VDEEabcdefg", "1", "103", "103"},
		{"vde", "VDEEabcdefg", "0", "103", "103"}, {"vde", "VDEEabcdefg", "1", "103", "103"},
		{"VDEEX", "VDEEabcdefg", "0", "103", "103"}, {"VDEEX", "VDEEabcdefg", "1", "103", "103"},
		{"VDE\x00", "VDEEabcdefg", "0", "103", "103"}, {"VDE\x00", "VDEEabcdefg", "1", "103", "103"},
		{"RMCE", "VDEEabcdefg", "0", "103", "103"}, {"RMCE", "VDEEabcdefg", "1", "103", "103"}, {"VDEE", "RMCEabcdefg", "0", "103", "103"},
		{"", "VDEEabcdefg", "0", "103", "103"}, {"AMCE", "AMCEabcdefg", "0", "103", "001"},
	} {
		for _, live := range []bool{true, false} {
			want := c.open
			allowedGameCodes = nil
			if live {
				want = c.live
				allowedGameCodes = []string{"VDE"}
			}
			f := lockdownLoginFields("1234567890123")
			f["gamecd"], f["gsbrcd"], f["unitcd"], f["cfc"] = []byte(c.game), []byte(c.save), []byte(c.unit), []byte("1234567890123456")
			if got := login("NAS", f)["returncd"]; got != want {
				t.Errorf("game %q, save %q, unitcd %q, live list %v: %s, want %s", c.game, c.save, c.unit, live, got, want)
			}
		}
	}
}

func TestLongAuthFieldName(t *testing.T) {
	logLevel4(t)
	for n, ok := range map[int]bool{maxAuthFieldName: true, maxAuthFieldName + 1: false} {
		r := httptest.NewRequest("POST", "/ac", strings.NewReader(url.Values{strings.Repeat("x", n): {"YQ**"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err := parseAuthRequest(r); (err == nil) != ok {
			t.Errorf("a name of %d characters: %v", n, err)
		}
	}
}
