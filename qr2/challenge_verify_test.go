package qr2

import "testing"

// Vectors computed with a verbatim Python 3 port of AltWFC's gamespy/gs_utility.py rc4_encrypt +
// prepare_rc4_base64 (only range()/buffer() changed for Python 3). NQP31X is dental2ds's key in game_list.tsv.
var gsVectors = []struct{ key, challenge, want string }{
	{"NQP31X", "ABCDEF00C0000201697D", "F6kgD1znolFVcdqGABG8djZPHSgA"},
	{"NQP31X", "zZ9qL200425A2C2B6A3D", "N0jv3xEfV2QtbMdA467ZaqRc9O4A"},
	{"9r3Rmy", "a1b2c300C0A80001F5E1", "FQJXUti1vMAGIAu8afQcxwns1BMA"},
}

func TestGsChallengeResponseVectors(t *testing.T) {
	for _, v := range gsVectors {
		if got := gsChallengeResponse(v.key, v.challenge); got != v.want {
			t.Errorf("gsChallengeResponse(%q, %q) = %q, want %q", v.key, v.challenge, got, v.want)
		}
	}
}

func challengePacket(reply string, nul bool) []byte {
	p := append([]byte{ChallengeRequest, 0x12, 0x34, 0x56, 0x78}, reply...)
	if nul {
		p = append(p, 0)
	}
	return p
}

func TestCheckChallengeReply(t *testing.T) {
	old := gameSecretKey
	defer func() { gameSecretKey = old }()
	gameSecretKey = func(name string) string {
		if name == "dental2ds" {
			return "NQP31X"
		}
		return ""
	}
	v := gsVectors[0]
	cases := []struct {
		name   string
		game   string
		packet []byte
		want   challengeCheck
	}{
		{"correct with NUL", "dental2ds", challengePacket(v.want, true), challengeOK},
		{"correct without NUL", "dental2ds", challengePacket(v.want, false), challengeOK},
		{"wrong reply", "dental2ds", challengePacket("AAAAAAAAAAAAAAAAAAAAAAAAAAAA", true), challengeMismatch},
		{"empty reply", "dental2ds", challengePacket("", true), challengeMismatch},
		{"header only", "dental2ds", []byte{ChallengeRequest, 1, 2, 3, 4}, challengeMismatch},
		{"unknown game", "nosuchgame", challengePacket(v.want, true), challengeUnknownGame},
	}
	for _, c := range cases {
		if got := checkChallengeReply(c.game, v.challenge, c.packet); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLogChallengeCheckContainsPanic: a panicking key lookup (missing game_list.tsv) must not escape.
func TestLogChallengeCheckContainsPanic(t *testing.T) {
	old := gameSecretKey
	defer func() { gameSecretKey = old }()
	gameSecretKey = func(string) string { panic("no game_list.tsv") }
	logChallengeCheck("test", "dental2ds", "x", challengePacket("y", true))
}
