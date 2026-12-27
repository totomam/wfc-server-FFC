package qr2

import (
	"bytes"
	"net"
	"time"
	"wwfc/logging"
)

// Batch 176: a console starts a new session ID for each search. When the old session at its address is still here, the new ID
// takes over once it has answered a challenge; until then the old one stays as it is and the heartbeat waits.

type nextSession struct {
	id        uint32
	heartbeat []byte
}

// nextRetries: how often the challenge is sent again, nextRetry apart, while there is no answer. A later
// heartbeat starts this again.
const nextRetries = 4

var nextRetry = time.Second

// holdNextSession reports whether this heartbeat belongs to a new session ID and has to wait for its challenge.
func holdNextSession(moduleName string, conn net.PacketConn, addr net.UDPAddr, id uint32, heartbeat []byte) bool {
	mutex.Lock()
	defer mutex.Unlock()
	s := sessions[makeLookupAddr(addr.String())]
	if s == nil || !s.Authenticated || s.SessionID == id || s.Challenge == "" {
		return false
	}
	if s.next == nil || s.next.id != id {
		logging.Info(moduleName, "New session ID; asking for proof")
	}
	s.next = &nextSession{id: id, heartbeat: bytes.Clone(heartbeat)}
	_, _ = conn.WriteTo(challengeRequest(id, s.Challenge), &addr)
	if !s.nextRunning {
		s.nextRunning = true
		go s.resendNext(conn, addr)
	}
	return true
}

func (session *Session) resendNext(conn net.PacketConn, addr net.UDPAddr) {
	for range nextRetries {
		time.Sleep(nextRetry)
		mutex.Lock()
		if session.next == nil || sessions[makeLookupAddr(addr.String())] != session {
			mutex.Unlock()
			break
		}
		p := challengeRequest(session.next.id, session.Challenge)
		mutex.Unlock()
		_, _ = conn.WriteTo(p, &addr)
	}
	mutex.Lock()
	session.nextRunning = false
	mutex.Unlock()
}

// startNextSession takes the answer of a new session ID. true: it was one, right or wrong.
func startNextSession(moduleName string, conn net.PacketConn, addr net.UDPAddr, session *Session, id uint32, packet []byte) bool {
	mutex.Lock()
	next, challenge, game := session.next, session.Challenge, session.Data["gamename"]
	mutex.Unlock()
	if next == nil || next.id != id {
		return false
	}
	if !challengeAccepted(moduleName, game, challenge, packet) {
		return true
	}
	mutex.Lock()
	if session.next != next || sessions[makeLookupAddr(addr.String())] != session {
		mutex.Unlock()
		return true
	}
	session.next, session.SessionID = nil, id
	markAuthenticatedSource(addr, id)
	mutex.Unlock()
	_, _ = conn.WriteTo(createResponseHeader(ClientRegisteredReply, id), &addr)
	heartbeat(moduleName, conn, addr, next.heartbeat)
	return true
}
