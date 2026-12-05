package common

import "testing"

// FuzzParseGameSpyMessage: the GPCM/GPSP and GameStats command parsers must return an error for bad input, never panic.
func FuzzParseGameSpyMessage(f *testing.F) {
	for _, s := range []string{
		`\login\\challenge\abc\authtoken\NDS1\partnerid\0\response\x\port\0\productid\1\gamename\dental2ds\namespaceid\16\sdkrevision\3\quiet\0\id\1\final\`,
		`\ka\\final\`,
		`\status\1\sesskey\1\statstring\\locstring\\final\`,
		`\auth\\gamename\dental2ds\response\x\port\0\id\1\final\`,
		`\setpd\\pid\1\ptype\3\dindex\0\kv\1\length\5\data\abcde\final\`,
		`\final\`,
		`\\final\`,
		`\a\b\final\\c\d\final\`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = ParseGameSpyMessage(s)
		_, _ = ParseGameStatsMessage(s)
	})
}
