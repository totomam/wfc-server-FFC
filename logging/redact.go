package logging

// Code audit of release 2dcfbc3, tier 3 item 9: a GameSpy/GameStats packet that fails to parse (gpcm/main.go,
// gamestats/main.go) gets logged in full under "Raw data:" - but the reason it failed to parse is exactly why
// there's no reliable way to pick out and redact just the sensitive fields (authtoken/challenge/response/
// password) from it first: the parse that would find those fields is the parse that just failed. Keeping only a
// short, fixed-length prefix is the one mitigation that works regardless of why or where the packet is
// malformed - it stays big enough to see what shape of garbage broke the parser (stray byte, wrong encoding,
// truncated field), never big enough to carry a real auth token, challenge, response or password through to a
// log file on disk.
const rawDataLogMaxLen = 24

// RawDataForLog is what every "Raw data:" log line (gpcm, gamestats) must pass raw packet text through first.
func RawDataForLog(s string) string {
	r := []rune(s)
	if len(r) <= rawDataLogMaxLen {
		return s
	}
	return string(r[:rawDataLogMaxLen]) + "...(truncated)"
}
