package nas

import "strings"

// AUD-05 (#266, FFC-DECOMP): optional game allowlist for NAS login (config allowedGameCodes). An FFC deployment sets
// "VDE"; empty = every game in game_list.tsv may log in (upstream behaviour).
var allowedGameCodes []string

func SetAllowedGameCodes(list string) {
	allowedGameCodes = nil
	for _, c := range strings.Split(list, ",") {
		if c = strings.ToUpper(strings.TrimSpace(c)); c != "" {
			allowedGameCodes = append(allowedGameCodes, c)
		}
	}
}

// gameAllowed: gamecd (4 chars, e.g. "VDEE") starts with an allowed prefix, or no list is set.
func gameAllowed(gamecd []byte) bool {
	if len(allowedGameCodes) == 0 {
		return true
	}
	g := strings.ToUpper(string(gamecd))
	for _, c := range allowedGameCodes {
		if strings.HasPrefix(g, c) {
			return true
		}
	}
	return false
}
