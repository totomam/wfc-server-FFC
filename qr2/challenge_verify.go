package qr2

import (
	"bytes"
	"encoding/base64"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// QR2 challenge response check (ops 2026-12-05, research item S2). LOG ONLY: the result is logged and nothing else
// changes. A session is still marked authenticated on any reply, as before, until live logs show real DS clients
// pass. Then the check can be made to gate authentication.
//
// The algorithm is GameSpy's "gsmsalg": a modified RC4 (the PRGA index also advances by each plaintext byte) keyed
// with the game's secret key from game_list.tsv, run over the challenge string the server sent, plus one trailing
// NUL byte, then standard base64. The client replies with that base64 string followed by a NUL. Reference:
// AltWFC (github.com/polaris-/dwc_network_server_emulator) gamespy/gs_utility.py rc4_encrypt / prepare_rc4_base64
// and gamespy_qr_server.py, which compares the reply bytes [5:-1].

// gsChallengeResponse returns the reply a client with secretKey should send for challenge.
func gsChallengeResponse(secretKey, challenge string) string {
	data := []byte(challenge)
	if secretKey != "" {
		var s [256]byte
		for i := range s {
			s[i] = byte(i)
		}
		j := 0
		for i := 0; i < 256; i++ {
			j = (j + int(s[i]) + int(secretKey[i%len(secretKey)])) & 0xff
			s[i], s[j] = s[j], s[i]
		}
		i, j := 0, 0
		for x, val := range data {
			i = (i + 1 + int(val)) & 0xff
			j = (j + int(s[i])) & 0xff
			s[i], s[j] = s[j], s[i]
			data[x] ^= s[(int(s[i])+int(s[j]))&0xff]
		}
	} else {
		// AltWFC returns no ciphertext for an empty key; only the NUL remains.
		data = data[:0]
	}
	return base64.StdEncoding.EncodeToString(append(data, 0))
}

// challengeReplyBody is the client's reply in a CHALLENGE packet: after the 1-byte type and 4-byte session ID, up
// to the terminating NUL.
func challengeReplyBody(packet []byte) []byte {
	if len(packet) <= 5 {
		return nil
	}
	body := packet[5:]
	if i := bytes.IndexByte(body, 0); i >= 0 {
		body = body[:i]
	}
	return body
}

type challengeCheck int

const (
	challengeOK challengeCheck = iota
	challengeMismatch
	challengeUnknownGame
)

// gameSecretKey looks up a game's secret key in game_list.tsv ("" if unknown). Replaced in tests.
var gameSecretKey = func(gameName string) string {
	if info := common.GetGameInfoByName(gameName); info != nil {
		return info.SecretKey
	}
	return ""
}

// checkChallengeReply compares a CHALLENGE packet's reply with the expected one for gameName and challenge.
func checkChallengeReply(gameName, challenge string, packet []byte) challengeCheck {
	key := gameSecretKey(gameName)
	if key == "" {
		return challengeUnknownGame
	}
	if string(challengeReplyBody(packet)) == gsChallengeResponse(key, challenge) {
		return challengeOK
	}
	return challengeMismatch
}

// logChallengeCheck logs the result of checkChallengeReply. It never changes anything and contains its own panics
// (game_list.tsv lookup), so a problem here can't skip work in the caller.
func logChallengeCheck(moduleName, gameName, challenge string, packet []byte) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error(moduleName, "QR2 challenge check failed:", r)
		}
	}()
	switch checkChallengeReply(gameName, challenge, packet) {
	case challengeOK:
		logging.Info(moduleName, "QR2 challenge OK", aurora.Cyan(gameName))
	case challengeMismatch:
		logging.Warn(moduleName, "QR2 challenge MISMATCH", aurora.Cyan(gameName), "reply length", aurora.Cyan(len(challengeReplyBody(packet))))
	case challengeUnknownGame:
		logging.Info(moduleName, "QR2 challenge not checked: no secret key for game", aurora.Cyan(gameName))
	}
}
