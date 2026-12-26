package gpcm

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"wwfc/ffcmatch"
)

// Fossil Fighters: Champions (dental2ds) status caps (FFC decomp NET-39, server half of NET-38/NET-04).
//
// The game copies status values into tiny stack buffers without a bound:
//   - DWC_GetCommonValueString copies a /KEY/value value into buf[4]
//     (DWCi_IsLockedBuddyStatus, DWC_ConnectToGameServerAsync), so a value of
//     12+ chars reaches the saved return address. The honest client only
//     writes /SCM/, /SCN/, /VER/90 and /LCK/ with small decimals.
//   - the friend's name from the locstring "MO=<digit>:NAME=<name>" is
//     wcscpy'd into a 9-halfword field, so the name may hold at most 8 chars.
// The server refuses such a status instead of relaying it to other players.

const ffcGameName = "dental2ds"

const (
	ffcMaxStatusValueLen = 3
	ffcMaxVerValueLen    = 10 // VER = the matchmaking version: stock 90, modded a u32 in decimal
	ffcMaxLocNameLen     = 8
)

// ffcStatStringValid reports whether every value in a "/KEY/value/KEY/value"
// status string is at most 3 characters long, except VER: up to 10 decimal
// digits (the FFC package puts its u32 matchmaking key there; the game itself
// never copies VER into a small buffer, only SCM, SCN and LCK).
func ffcStatStringValid(statstring string) bool {
	if statstring == "" {
		return true
	}
	if !strings.HasPrefix(statstring, "/") {
		return false
	}
	if strings.Contains(statstring, "|") {
		return false // the separator of the whole status line
	}
	parts := strings.Split(statstring[1:], "/")
	if n := len(parts); n > 0 && n%2 == 1 && parts[n-1] == "" {
		parts = parts[:n-1] // a closing slash
	}
	if len(parts)%2 != 0 {
		return false
	}
	for i := 1; i < len(parts); i += 2 {
		if !ffcStatusKey(parts[i-1]) {
			return false
		}
		if parts[i-1] == "VER" {
			if !ffcDecimal(parts[i], ffcMaxVerValueLen) {
				return false
			}
			continue
		}
		if len(parts[i]) > ffcMaxStatusValueLen {
			return false
		}
	}
	return true
}

// ffcStatusKey: the game's keys are three capital letters (SCM, SCN, VER, LCK).
func ffcStatusKey(k string) bool {
	if len(k) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if k[i] < 'A' || k[i] > 'Z' {
			return false
		}
	}
	return true
}

func ffcDecimal(v string, max int) bool {
	if v == "" || len(v) > max {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// ffcLocStringValid reports whether locstring is empty or
// "MO=<digit>:NAME=<at most 8 chars>" (what the game sends, e.g. "MO=1:NAME=Dino";
// s139-online: the first NET-39 version expected "MO_<d>_NAME_" and refused every
// real FFC status, so friends never saw each other's slot).
func ffcLocStringValid(locstring string) bool {
	if locstring == "" {
		return true
	}
	if len(locstring) < 3+1+6 || !strings.HasPrefix(locstring, "MO=") {
		return false
	}
	if c := locstring[3]; c < '0' || c > '9' {
		return false
	}
	name, ok := strings.CutPrefix(locstring[4:], ":NAME=")
	if !ok || !utf8.ValidString(name) {
		return false
	}
	// The game turns the UTF-8 name into UTF-16 halfwords: count those (a character outside the BMP takes two).
	return len(utf16.Encode([]rune(name))) <= ffcMaxLocNameLen
}

// ffcStatusValid applies both checks.
func ffcStatusValid(statstring, locstring string) bool {
	return ffcStatStringValid(statstring) && ffcLocStringValid(locstring)
}

// ffcRelayAllowed: a status may reach a dental2ds player only if it passes
// the caps (second guard, in case the sender is not itself a dental2ds session).
func ffcRelayAllowed(receiver, sender *GameSpySession) bool {
	if receiver.GameName != ffcGameName && sender.GameName != ffcGameName {
		return true
	}
	return ffcStatusValid(sender.StatString, sender.LocString)
}

// ffcJPNameLen: names are at most 4 characters in the Japanese game, 8 in the US one (batch 111).
const ffcJPNameLen = 4

// ffcNameFor returns a status or locstring as a console with gameCode can take it: for the Japanese game the friend's
// name is cut to its length, as the relay does with the names in a battle. Only what is shown there changes.
func ffcNameFor(gameCode, s string) string {
	const key = ":NAME="
	i := strings.Index(s, key)
	if gameCode != ffcmatch.GameCodeJP || i < 0 {
		return s
	}
	start := i + len(key)
	end := len(s)
	if j := strings.IndexByte(s[start:], '|'); j >= 0 {
		end = start + j
	}
	units := 0
	for k, r := range s[start:end] {
		if units += len(utf16.Encode([]rune{r})); units > ffcJPNameLen {
			return s[:start+k] + s[end:]
		}
	}
	return s
}

// ffcWireBytes undoes the GPCM reader's one-rune-per-byte copy (gpcm/main.go), giving back the exact bytes the game
// sent. A Japanese name such as "りゅうか" arrives as 12 UTF-8 bytes; read as 12 runes it failed the 8-character check
// (every Japanese player's status was refused, so friends never saw them online), and relayed as runes each byte
// above 0x7f went out as two bytes (a garbled name). The result is stored and relayed as is. Strings that already
// hold a rune above 0xff (not from the reader) are returned unchanged.
func ffcWireBytes(s string) string {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return s
		}
		b = append(b, byte(r))
	}
	return string(b)
}
