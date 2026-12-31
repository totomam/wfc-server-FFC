package main

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Cross-region friend codes (batch 61, pulled in batch 62 because stock US vs stock JP battles crashed;
// RE-ENABLED batch 74 now the server relay transcodes those battles). A friend code is the profile id plus a
// check part the DS derives from the game's own code (VDEE = the English release, VDEJ = the Japanese one;
// DWC_Acc_CheckFriendKey), so each version rejects the other's codes as invalid. Friending is mutual and each
// side's game checks the code with its OWN version's rules, so to be friends across versions each player hands
// the other a code in the OTHER version's format: a US player gives a JP friend a JP-format code, and a JP
// player gives a US friend a US-format code. The game server keeps friends by profile id, so the same account
// with the other version's check part is the same friend there. /code shows the other version's code too, but
// only while the server relay is on (otherwise the battle would connect direct and crash — the batch 62
// reason), so nobody is handed a code they can't actually use.

const (
	gameEnglish  = "VDEE"
	gameJapanese = "VDEJ"
)

// friendCodeFor: the 12-digit friend code of pid as a game with code gameID shows it (DS: the MD5 friend key).
func friendCodeFor(pid uint32, gameID string) string {
	if pid == 0 || len(gameID) != 4 {
		return ""
	}
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint32(buf, pid)
	buf[4], buf[5], buf[6], buf[7] = gameID[3], gameID[2], gameID[1], gameID[0]
	sum := md5.Sum(buf)
	return fmt.Sprintf("%012d", uint64(pid)|(uint64(sum[0]&0xfe)<<31))
}

// bothCodes: the codes that friends with the US and with the Japanese game add for the player whose own friend code is code. ok = false:
// neither version shows a code like this, or it is the same in both and the player's game isn't known.
func bothCodes(code string) (us, jp string, ok bool) {
	pid, game := codeVersion(code)
	if game == "" {
		return "", "", false
	}
	return friendCodeFor(pid, gameEnglish), friendCodeFor(pid, gameJapanese), true
}

// sameInBoth: which game the players have whose friend code is the same in both versions (about 1 in 128: the check part is 7
// bits). The game server says it with each profile (noteGame).
var sameInBoth sync.Map // "123456789012" -> "VDEJ"

func noteGame(p Profile) {
	if (p.Game == gameEnglish || p.Game == gameJapanese) && friendCodeFor(p.ProfileID, gameEnglish) == friendCodeFor(p.ProfileID, gameJapanese) {
		sameInBoth.Store(friendCodeFor(p.ProfileID, p.Game), p.Game)
	}
}

// codeVersion: the profile a friend code belongs to (its low 32 bits) and which version of the game shows the code like this
// ("" = neither, not a code, or a code that is the same in both when the player's game isn't known).
func codeVersion(code string) (pid uint32, gameID string) {
	n, err := strconv.ParseUint(strings.NewReplacer(" ", "", "-", "").Replace(code), 10, 64)
	if err != nil {
		return 0, ""
	}
	pid, code = uint32(n), fmt.Sprintf("%012d", n)
	us, jp := friendCodeFor(pid, gameEnglish) == code, friendCodeFor(pid, gameJapanese) == code
	switch {
	case us && jp:
		if g, ok := sameInBoth.Load(code); ok {
			gameID = g.(string)
		}
	case us:
		gameID = gameEnglish
	case jp:
		gameID = gameJapanese
	}
	return pid, gameID
}

// friendCodeTypo: neither version of the game shows the 12 digits d as a friend code (the check part doesn't fit), so a digit is
// probably wrong. Nobody checked which game id every modded copy uses for its codes: this is a reason to ask again, never to refuse.
func friendCodeTypo(d string) bool {
	n, err := strconv.ParseUint(d, 10, 64)
	return err != nil || friendCodeFor(uint32(n), gameEnglish) != d && friendCodeFor(uint32(n), gameJapanese) != d
}

// codeFor (batch 152): code as a player whose own code is viewer can add it: the same one, or the other
// version's when the two play different versions, because each game refuses the other's codes.
func codeFor(viewer, code string) string {
	_, v := codeVersion(viewer)
	pid, c := codeVersion(code)
	if v == "" || c == "" || v == c {
		return code
	}
	return friendCodeFor(pid, v)
}

// profilesFor: ps with the friend codes the owner of viewer's games can add. A game that viewer has in the same version keeps
// its code.
func profilesFor(viewer, ps []Profile) []Profile {
	has, other := map[string]bool{}, ""
	for _, p := range viewer {
		if _, g := codeVersion(p.FriendCode); g != "" {
			has[g], other = true, p.FriendCode
		}
	}
	out := append([]Profile(nil), ps...)
	for i := range out {
		if _, g := codeVersion(out[i].FriendCode); !has[g] {
			out[i].FriendCode = codeFor(other, out[i].FriendCode)
		}
	}
	return out
}
