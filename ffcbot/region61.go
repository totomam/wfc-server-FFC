package main

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Cross-region friend codes (batch 61, pulled in batch 62 because stock US vs stock JP battles crashed;
// RE-ENABLED batch 74 now the server relay transcodes those battles). A friend code is the profile id plus a
// check part the DS derives from the game's own code (VDEE = the English release, VDEJ = the Japanese one;
// DWC_Acc_CheckFriendKey), so each version rejects the other's codes as invalid. Friending is mutual and each
// side's game checks the code with its OWN version's rules, so to be friends across versions each player hands
// the other a code in the OTHER version's format: a US player gives a JP friend a JP-format code, and a JP
// player gives a US friend a US-format code. The game server keeps friends by profile id, so the same account
// with the other version's check part is the same friend there. /crosscode shows that other-version code, but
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

// otherVersionCode: for a profile whose own friend code is code, the code a player of the other version adds,
// and that version's name ("", "" when the code matches neither version, e.g. an unexpected game).
func otherVersionCode(pid uint32, code string) (other, version string) {
	own := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, code)
	switch own {
	case friendCodeFor(pid, gameEnglish):
		return friendCodeFor(pid, gameJapanese), "Japanese"
	case friendCodeFor(pid, gameJapanese):
		return friendCodeFor(pid, gameEnglish), "English"
	}
	return "", ""
}

// codeVersion: the profile a friend code belongs to (its low 32 bits) and which version of the game shows the code like this
// ("" = neither, or not a code).
func codeVersion(code string) (pid uint32, gameID string) {
	n, err := strconv.ParseUint(strings.NewReplacer(" ", "", "-", "").Replace(code), 10, 64)
	if err != nil {
		return 0, ""
	}
	pid = uint32(n)
	for _, g := range []string{gameEnglish, gameJapanese} {
		if friendCodeFor(pid, g) == fmt.Sprintf("%012d", n) {
			return pid, g
		}
	}
	return pid, ""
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

// CrossCodeText renders /crosscode: each linked game's friend code in the OTHER version's format, labelled by
// which version's friends it is for. Works both ways (a US player sees a Japanese-version code; a JP player
// sees an English-version code).
func CrossCodeText(ps []Profile) (string, bool) {
	if len(ps) == 0 {
		return "No game linked yet. Use `/link` with your friend code first.", false
	}
	var lines []string
	for _, p := range ps {
		other, version := otherVersionCode(p.ProfileID, p.FriendCode)
		if other == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("**%s** — give this to %s-version friends: `%s`", escapeName(p.Name), version, fmtFC(other)))
	}
	if len(lines) == 0 {
		return "No cross-region code is available for your game(s).", false
	}
	return strings.Join(lines, "\n") + "\n-# Your friend adds this; they give you theirs the same way. You battle through the server.", true
}

// cmdCrossCode answers /crosscode. It refuses while the server relay is off, so cross-region friends are never
// handed a code that would make their battle connect direct and crash.
func (b *Bot) cmdCrossCode(i *discordgo.InteractionCreate) {
	user := i.Member.User.ID
	b.defer_(i, false)
	ctx, cancel := b.ctx()
	defer cancel()
	on, err := b.api.CrossRegionOn(ctx)
	if err != nil {
		b.replyPrivateAfterPublicDefer(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	if !on {
		b.replyPrivateAfterPublicDefer(i, "Cross-region play isn't switched on yet. Once it is, this will show the friend code to give players on the other game version.")
		return
	}
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		b.replyPrivateAfterPublicDefer(i, "The game server didn't answer. Try again in a minute.")
		return
	}
	text, ok := CrossCodeText(ps)
	if !ok {
		b.replyPrivateAfterPublicDefer(i, text)
		return
	}
	b.editReply(i, text)
}
