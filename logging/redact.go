package logging

import (
	"regexp"
	"strconv"
)

// Code audit of release 2dcfbc3, tier 3 item 9: a GameSpy/GameStats packet that fails to parse (gpcm/main.go,
// gamestats/main.go) gets logged in full under "Raw data:" - but the reason it failed to parse is exactly why
// there's no reliable way to pick out and redact just the sensitive fields (authtoken/challenge/response/
// password) from it first: the parse that would find those fields is the parse that just failed. Keeping only a
// short, fixed-length prefix is the one mitigation that works regardless of why or where the packet is
// malformed - it stays big enough to see what shape of garbage broke the parser (stray byte, wrong encoding,
// truncated field), never big enough to carry a real auth token, challenge, response or password through to a
// log file on disk.
//
// Review of 975a919: 8 runes, not 24. 24 still reached into the first field's value (e.g. \login\\challenge\
// plus part of the challenge); 8 covers roughly the command name only. The packet's total length is appended
// instead, which is what actually helps tell a truncated packet from a malformed one.
const rawDataLogMaxLen = 8

// RawDataForLog is what every "Raw data:" log line (gpcm, gamestats, gpsp, nas form values) must pass raw packet text through first.
func RawDataForLog(s string) string {
	r := []rune(s)
	if len(r) <= rawDataLogMaxLen {
		return s
	}
	return string(r[:rawDataLogMaxLen]) + "...(truncated, " + strconv.Itoa(len(s)) + " bytes)"
}

var sakeSecretRe = regexp.MustCompile(`(<(?:\w+:)?(?:loginTicket|secretKey)>)[^<]*(</)`)

// RedactSakeSecrets blanks the loginTicket and secretKey element contents of a SAKE SOAP body before it is logged.
func RedactSakeSecrets(s string) string {
	return sakeSecretRe.ReplaceAllString(s, "${1}<redacted>${2}")
}
