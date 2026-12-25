package common

import "strings"

// IsFFC: a game code or a save code of Fossil Fighters: Champions, any region (VDEE, VDEJ). It is a DS game. A login names
// its game itself; the save code is what the server keeps, so check that one too.
func IsFFC(code string) bool { return len(code) >= 3 && strings.EqualFold(code[:3], "VDE") }

// ValidGameCode: four letters or digits, as every game sends it.
func ValidGameCode(code string) bool {
	if len(code) != 4 {
		return false
	}
	for _, c := range []byte(code) {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}
