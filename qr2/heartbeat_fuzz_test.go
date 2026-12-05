package qr2

import "testing"

// FuzzQR2Packet: the QR2 heartbeat payload parser and the CHALLENGE reply check must not panic on any datagram.
// (handleConnection itself recovers every panic, which would hide them from a fuzzer, so the parsers are fuzzed
// directly.)
func FuzzQR2Packet(f *testing.F) {
	f.Add(append([]byte{HeartbeatRequest, 0, 0, 0, 1}, "gamename\x00dental2ds\x00publicip\x000\x00dwc_mtype\x000\x00dwc_hoststate\x002\x00unknown\x00x\x00\x00"...))
	f.Add(append([]byte{HeartbeatRequest, 0, 0, 0, 1}, "+conn_1\x001\x00rk\x00vs_3\x00gamename\x00mariokartwii\x00ev\x005000\x00"...))
	f.Add(append([]byte{ChallengeRequest, 0, 0, 0, 1}, "F6kgD1znolFVcdqGABG8djZPHSgA\x00"...))
	f.Add([]byte{HeartbeatRequest, 0, 0, 0, 1})
	old := gameSecretKey
	defer func() { gameSecretKey = old }()
	gameSecretKey = func(name string) string {
		if name == "dental2ds" {
			return "NQP31X"
		}
		return ""
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 5 {
			return // the listener drops shorter datagrams (main.go: n < 5)
		}
		_, payload, _ := parseHeartbeat(data)
		_ = checkValidRating("fuzz", payload)
		_, _ = isPublicMatchRegion(payload["rk"])
		_ = checkChallengeReply("dental2ds", "ABCDEF00C0000201697D", data)
		_ = checkChallengeReply(payload["gamename"], payload["challenge"], data)
	})
}
