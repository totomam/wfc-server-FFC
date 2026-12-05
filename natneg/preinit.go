package natneg

import (
	"net"
	"time"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

const (
	NNPreInitWaitingForClient  = 0x00
	NNPreInitWaitingForMatchup = 0x01
	NNPreInitReady             = 0x02
)

// typedef struct _PreinitPacket
// {
//     unsigned char clientindex;
//     unsigned char state;
//     int clientID;
// } PreinitPacket;

func (session *NATNEGSession) handlePreinit(conn net.PacketConn, addr net.Addr, buffer []byte, moduleName string, version byte) {
	if len(buffer) < 6 {
		logging.Error(moduleName, "Invalid packet size")
		return
	}

	if len(buffer) > 6 {
		logging.Warn(moduleName, "Stray", len(buffer)-6, "bytes after packet")
	}

	clientIndex := buffer[0]
	// state := buffer[1]
	// clientID := binary.BigEndian.Uint32(buffer[2:6])

	// Not exactly sure how this is supposed to work.
	// NATNEG internally calls it "ACE queuing", but the games don't seem to take advantage of any potential "queuing" functionality.
	// Hopefully just returning "ready" will cause the games to continue with NATNEG as normal.

	packet := createPacketHeader(version, NNPreInitReply, session.Cookie)
	buffer[1] = NNPreInitReady
	packet = append(packet, buffer[:6]...)
	_, _ = conn.WriteTo(packet, addr)

	session.scheduleCookieFallback(addr)
	session.checkPreinitSpeedup(moduleName, clientIndex)
}

// preinitNow is a seam for tests.
var preinitNow = time.Now

// preinitFastGap: how far below the stock ~500ms NN_PREINIT resend cadence (decomp 2026-12-05,
// ov001/SendPreInitPacket.c / NegotiateThink.c: resend every 500ms, up to 10 resends) a gap between one client
// index's consecutive PREINITs must be before it is "suspected" rather than ordinary jitter. 350ms leaves 150ms
// of slack under stock cadence while still catching anything meaningfully faster - a 2x speed-up halves every
// gap to ~250ms, well under this.
const preinitFastGap = 350 * time.Millisecond

// checkPreinitSpeedup is purely observational (ops/decomp 2026-12-05, the toto/Bucket white-screen report): it
// never changes a retry, a timeout, or anything else about the negotiation, only logs once per session if a
// client's own PREINIT retransmits are running well under the cadence a stock client uses. Expects
// session.mutex to already be held by the caller (handleConnection holds it for every command that reaches
// handlePreinit).
func (session *NATNEGSession) checkPreinitSpeedup(moduleName string, clientIndex byte) {
	if session.speedupFlagged {
		return
	}
	now := preinitNow()
	if session.lastPreinit == nil {
		session.lastPreinit = map[byte]time.Time{}
	}
	prev, ok := session.lastPreinit[clientIndex]
	session.lastPreinit[clientIndex] = now
	if !ok {
		return // first PREINIT seen from this client index: no gap to measure yet
	}
	if gap := now.Sub(prev); gap < preinitFastGap {
		session.speedupFlagged = true
		logging.Notice(moduleName, "Speed-up suspected:", aurora.Cyan(session.Cookie),
			"PREINIT gap", aurora.Cyan(gap.Round(time.Millisecond).String()), "is well under the stock ~500ms resend cadence")
	}
}
