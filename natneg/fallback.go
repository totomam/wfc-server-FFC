package natneg

import (
	"net"
	"time"
	"wwfc/qr2"
)

// How long to wait after a guest's NN_PREINIT before checking whether the
// server ever saw the matching TCP 28910 SendMessage cookie push. Chosen to
// be comfortably longer than the ~1s gap observed between group creation and
// that SendMessage in successful matches.
const natnegCookieFallbackDelay = 1500 * time.Millisecond

// scheduleCookieFallback arms a one-shot check, ~1.5s from now, that asks
// the QR2 package to push this session's NATNEG cookie to the sender's match
// host if the normal TCP SendMessage cookie push never reached the server.
//
// Only the first call for a given session arms a timer; later PREINIT
// retransmits for the same session are no-ops here. The actual decision of
// whether anything needs to be sent (and to whom) is entirely up to
// qr2.NatnegCookieFallback - this just schedules the check.
//
// Expects session.mutex to already be held by the caller (handleConnection
// holds it for every command except NN_NATIFY/NN_ADDRESS_CHECK, which don't
// reach handlePreinit).
func (session *NATNEGSession) scheduleCookieFallback(addr net.Addr) {
	if session.fallbackScheduled {
		return
	}
	session.fallbackScheduled = true

	cookie := session.Cookie
	guestAddr := addr.String()

	time.AfterFunc(natnegCookieFallbackDelay, func() {
		qr2.NatnegCookieFallback(cookie, guestAddr)
	})
}
