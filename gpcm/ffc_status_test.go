package gpcm

import (
	"strings"
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// dentalPair logs in two mutual dental2ds friends: sender (pid 9001, conn 91)
// and receiver (pid 9002, conn 92).
func dentalPair(t *testing.T) (*GameSpySession, *GameSpySession) {
	t.Helper()
	startFakeFrontend(t)
	g := &GameSpySession{ConnIndex: 91, LoggedIn: true, LoginInfoSet: true, DeviceAuthenticated: true, GameName: "dental2ds",
		ModuleName: "test", User: database.User{ProfileId: 9001},
		FriendList: []uint32{9002}, AuthFriendList: []uint32{9002}}
	r := &GameSpySession{ConnIndex: 92, LoggedIn: true, LoginInfoSet: true, DeviceAuthenticated: true, GameName: "dental2ds",
		ModuleName: "test", User: database.User{ProfileId: 9002},
		FriendList: []uint32{9001}, AuthFriendList: []uint32{9001}}
	mutex.Lock()
	sessions[9001], sessions[9002] = g, r
	mutex.Unlock()
	t.Cleanup(func() {
		mutex.Lock()
		delete(sessions, 9001)
		delete(sessions, 9002)
		mutex.Unlock()
		takeSent(91)
		takeSent(92)
	})
	takeSent(91)
	takeSent(92)
	return g, r
}

func statusCmd(stat, loc string) common.GameSpyCommand {
	return common.GameSpyCommand{Command: "status", CommandValue: "1",
		OtherValues: map[string]string{"statstring": stat, "locstring": loc}}
}

// TestFFCStatusCaps (NET-39 a): over-long /KEY/value values and names longer
// than 8 chars in the locstring are not relayed to a dental2ds friend.
func TestFFCStatusCaps(t *testing.T) {
	cases := []struct {
		name, stat, loc string
		relayed         bool
	}{
		{"honest", "/SCM/1/SCN/0/VER/90/LCK/0", "MO=1:NAME=HUNTER", true},
		{"honest-8-char-name", "/SCM/2/SCN/1/VER/90/LCK/1", "MO=0:NAME=ABCDEFGH", true},
		{"modded-ver", "/SCM/2/SCN/1/VER/1694463616/LCK/0", "MO=1:NAME=Dino", true},
		{"empty", "", "", true},
		{"long-LCK", "/SCM/1/SCN/0/VER/90/LCK/" + strings.Repeat("A", 12), "MO=1:NAME=HUNTER", false},
		{"4-char-value", "/LCK/1234", "MO=1:NAME=HUNTER", false},
		{"long-SCM", "/SCM/1234/VER/90", "MO=1:NAME=HUNTER", false},
		{"11-digit-ver", "/VER/16944636160", "MO=1:NAME=Dino", false},
		{"non-digit-ver", "/VER/12ab", "MO=1:NAME=Dino", false},
		{"9-char-name", "/VER/90", "MO=1:NAME=ABCDEFGHI", false},
		{"bad-loc-shape", "/VER/90", "MO=X:NAME=A", false},
		{"closing-slash", "/SCM/1/SCN/0/", "MO=1:NAME=HUNTER", true},
		{"long-key", "/SCMSCMSCMSCMSCM/1", "MO=1:NAME=HUNTER", false},
		{"key-without-value", "/SCM/1/" + strings.Repeat("A", 12), "MO=1:NAME=HUNTER", false},
		{"separator", "/SCM/1|/VER/90", "MO=1:NAME=HUNTER", false},
		{"old-underscore-shape", "/VER/90", "MO_1_NAME_HUNTER", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, _ := dentalPair(t)
			g.setStatus(statusCmd(c.stat, c.loc))
			sent := takeSent(92)
			if got := len(sent) > 0; got != c.relayed {
				t.Fatalf("relayed=%v, want %v (sent %q)", got, c.relayed, sent)
			}
			if c.relayed && !strings.Contains(sent[0], c.loc) {
				t.Fatalf("relayed status %q lacks locstring %q", sent[0], c.loc)
			}
		})
	}
}

// TestFFCBuddyMessagePinned (NET-39 c): only GPCM3vMAT/GPCM11vMAT/GPCM90vMAT
// buddy messages are accepted; "GPCM90" + 20 non-'v' bytes is rejected and
// nothing reaches the friend.
func TestFFCBuddyMessagePinned(t *testing.T) {
	for _, msg := range []string{
		"GPCM90" + strings.Repeat("A", 20),
		"GPCM3" + strings.Repeat("x", 20),
		"GPCM90vMAT\x03" + strings.Repeat("!", 20), // bad base64 payload
	} {
		g, _ := dentalPair(t)
		g.bestieMessage(common.GameSpyCommand{Command: "bm", CommandValue: "1",
			OtherValues: map[string]string{"t": "9002", "msg": msg}})
		if sent := takeSent(92); len(sent) != 0 {
			t.Fatalf("message %q relayed: %q", msg, sent)
		}
		if g.WriteBuffer != "" {
			t.Fatalf("message %q queued a reply %q", msg, g.WriteBuffer)
		}
		if sent := takeSent(91); len(sent) == 0 || !strings.Contains(sent[0], "\\error\\") {
			t.Fatalf("message %q: sender got no error, sent %q", msg, sent)
		}
	}
}

// TestFFCStatusRelayGuard: a sender that is not itself a dental2ds session
// still cannot push an over-long status to a dental2ds friend.
func TestFFCStatusRelayGuard(t *testing.T) {
	g, _ := dentalPair(t)
	g.GameName = "othergame"
	g.setStatus(statusCmd("/LCK/"+strings.Repeat("A", 12), "MO_1_NAME_HUNTER"))
	if sent := takeSent(92); len(sent) != 0 {
		t.Fatalf("over-long status relayed to dental2ds friend: %q", sent)
	}
}

// asReceived: s as the GPCM reader stores it (one rune per received byte, gpcm/main.go).
func asReceived(s string) string {
	r := make([]rune, 0, len(s))
	for i := 0; i < len(s); i++ {
		r = append(r, rune(s[i]))
	}
	return string(r)
}

// TestFFCStatusJapaneseName (batch 62): the Japanese release sends its name as UTF-8; a 4-character name is 12 bytes.
// It used to count as 12 characters (refused: Japanese players never showed online to friends); now it is accepted
// and relayed as the same bytes the game sent, while the 8-character (UTF-16) cap still holds.
func TestFFCStatusJapaneseName(t *testing.T) {
	cases := []struct {
		name, loc string
		relayed   bool
	}{
		{"jp-4", "MO=3:NAME=りゅうか", true},
		{"jp-8", "MO=3:NAME=あいうえおかきく", true},
		{"jp-9", "MO=3:NAME=あいうえおかきくけ", false},
		{"non-bmp-5", "MO=3:NAME=😀😀😀😀😀", false}, // 10 UTF-16 halfwords
		{"non-bmp-4", "MO=3:NAME=😀😀😀😀", true},
		{"bad-utf8", "MO=3:NAME=\xff\xfe", false},
		{"ascii", "MO=1:NAME=Dino", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, _ := dentalPair(t)
			g.setStatus(statusCmd("/SCM/1/SCN/0/VER/90/LCK/0", asReceived(c.loc)))
			sent := takeSent(92)
			if got := len(sent) > 0; got != c.relayed {
				t.Fatalf("relayed=%v, want %v (sent %q)", got, c.relayed, sent)
			}
			if c.relayed && !strings.Contains(sent[0], "|ls|"+c.loc+"|") {
				t.Fatalf("relayed status %q lacks the original bytes of %q", sent[0], c.loc)
			}
		})
	}
}

// The status itself is a small number.
func TestB167StatusNumber(t *testing.T) {
	for status, relayed := range map[string]bool{"0": true, "1": true, "6": true, "": false, "123": false, "1|ss|x": false, "a": false} {
		g, _ := dentalPair(t)
		c := statusCmd("/SCM/1", "MO=1:NAME=HUNTER")
		c.CommandValue = status
		g.setStatus(c)
		if got := len(takeSent(92)) > 0; got != relayed {
			t.Errorf("%q: relayed %v", status, got)
		}
	}
}
