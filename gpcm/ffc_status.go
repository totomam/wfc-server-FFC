package gpcm

import (
	"strings"
	"unicode/utf8"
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
	parts := strings.Split(statstring[1:], "/")
	for i := 1; i < len(parts); i += 2 {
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
	return utf8.RuneCountInString(name) <= ffcMaxLocNameLen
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
