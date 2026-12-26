package qr2

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// How long a session has to answer a QR2 challenge before it's dropped.
// Previously 5 retries at 1s each (5s total); widened to ~15s since 9 of 53
// removed sessions in one audit were removed at exactly the old 5s mark,
// i.e. real clients that would have answered given a bit more time.
const (
	challengeRetryCount    = 7 // the first challengeQuick one interval apart, then three: 15 s as before
	challengeQuick         = 3
	challengeRetryInterval = 1 * time.Second
)

func challengeRequest(sessionID uint32, challenge string) []byte {
	p := append(createResponseHeader(ChallengeRequest, sessionID), challenge...)
	return append(p, 0)
}

func sendChallenge(conn net.PacketConn, addr net.UDPAddr, session Session, lookupAddr uint64) {
	challenge := session.Challenge
	if challenge == "" {
		// Generate challenge
		addrString := strings.Split(addr.String(), ":")
		var hexIP string
		for _, i := range strings.Split(addrString[0], ".") {
			val, err := strconv.ParseUint(i, 10, 64)
			if err != nil {
				panic(err)
			}

			hexIP += fmt.Sprintf("%02X", val)
		}

		port, err := strconv.ParseUint(addrString[1], 10, 64)
		if err != nil {
			panic(err)
		}

		hexPort := fmt.Sprintf("%04X", port)

		challenge = common.RandomString(6) + "00" + hexIP + hexPort
		mutex.Lock()
		if sessionPtr := sessions[lookupAddr]; sessionPtr != nil {
			if sessionPtr.Challenge == "" {
				sessionPtr.Challenge = challenge
			}
			challenge = sessionPtr.Challenge // two first heartbeats at once share one
		} else {
			mutex.Unlock()
			return
		}
		mutex.Unlock()
	}

	response := challengeRequest(session.SessionID, challenge)

	// One resend loop per session: a further heartbeat gets one direct answer.
	mutex.Lock()
	sessionPtr := sessions[lookupAddr]
	if sessionPtr == nil {
		mutex.Unlock()
		return
	}
	running := sessionPtr.challenging
	sessionPtr.challenging = true
	mutex.Unlock()
	if running {
		_, _ = conn.WriteTo(response, &addr)
		return
	}

	go func() {
		defer func() {
			mutex.Lock()
			sessionPtr.challenging = false
			mutex.Unlock()
		}()
		for i := 0; i < challengeRetryCount; i++ {
			_, err := conn.WriteTo(response, &addr)

			if i < challengeQuick {
				time.Sleep(challengeRetryInterval)
			} else { // batch 169: an address that never answers gets fewer packets
				time.Sleep(3 * challengeRetryInterval)
			}

			if err != nil {
				continue
			}

			mutex.Lock()
			session, ok := sessions[lookupAddr]
			if !ok || session != sessionPtr || session.Authenticated || session.LastKeepAlive < time.Now().UTC().Unix()-60 {
				mutex.Unlock()
				return
			}
			addr = session.Addr
			response = challengeRequest(session.SessionID, session.Challenge)
			mutex.Unlock()
		}
		logging.Info("QR2", "Failed to send challenge to", aurora.Cyan(addr.String()))
		mutex.Lock()
		defer mutex.Unlock()
		if sessions[lookupAddr] != sessionPtr {
			return // another session has this address now
		}
		// A challenge timeout isn't the player leaving a match - the session may
		// never have finished authenticating at all - so it's never abandon-eligible.
		removeSession(lookupAddr, false)
	}()
}
