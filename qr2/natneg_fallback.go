package qr2

import (
	"encoding/binary"
	"net"
	"strconv"
	"sync"
	"time"

	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Fallback module name. Deliberately does not include any player address -
// see the "Don't log player IPs" note on NatnegCookieFallback below.
const natnegFallbackModule = "QR2/NATNEG_FALLBACK"

// Retry cadence for the guest-session lookup below. These are vars rather
// than consts so tests can shrink them instead of sleeping for real.
var (
	natnegFallbackRetryInterval = 250 * time.Millisecond
	natnegFallbackRetryDuration = 3 * time.Second
)

var (
	sentNatnegCookiesMutex sync.Mutex
	sentNatnegCookies      = map[uint32]time.Time{}
)

// markNatnegCookieSent records that the NATNEG cookie for a match has been
// pushed to its host, whether via the normal guest-driven TCP 28910
// SendMessage path (serverbrowser -> SendClientMessage) or the PREINIT
// fallback in this file. Both paths funnel through processClientMessage,
// which calls this, so either one marks the cookie as delivered for the
// other to see.
func markNatnegCookieSent(cookie uint32) {
	sentNatnegCookiesMutex.Lock()
	defer sentNatnegCookiesMutex.Unlock()

	now := time.Now()
	sentNatnegCookies[cookie] = now

	// Opportunistically prune old entries so this doesn't grow forever.
	for c, t := range sentNatnegCookies {
		if now.Sub(t) > time.Minute {
			delete(sentNatnegCookies, c)
		}
	}
}

func natnegCookieAlreadySent(cookie uint32) bool {
	sentNatnegCookiesMutex.Lock()
	defer sentNatnegCookiesMutex.Unlock()

	_, sent := sentNatnegCookies[cookie]
	return sent
}

// findGuestSessionByIP returns the unique QR2 session with the given IP that
// is currently a non-host member of some group, or nil if there is no such
// session, or more than one (ambiguous - we'd rather do nothing than guess
// wrong and push a cookie to the wrong host).
//
// Matching is by IP only, not IP:port: a client's NATNEG UDP socket (27901)
// and its QR2 heartbeat UDP socket (27900) are different local sockets and
// commonly end up with different NAT-mapped source ports, so an exact
// address match can't be used here the way it is for the QR2 session table
// itself.
func findGuestSessionByIP(ip net.IP) *Session {
	mutex.Lock()
	defer mutex.Unlock()

	var found *Session
	for _, session := range sessions {
		if !session.Addr.IP.Equal(ip) {
			continue
		}

		if session.groupPointer == nil || session.groupPointer.server == session {
			// Not in a group, or it's a group's own host - not a guest.
			continue
		}

		if found != nil {
			// More than one candidate guest session on this IP: ambiguous.
			return nil
		}

		found = session
	}

	return found
}

// NatnegCookieFallback is called by the natneg package roughly 1.5s after a
// guest's NN_PREINIT, if by then the server never logged the normal "Send NN
// cookie" push for that cookie - i.e. the guest's TCP 28910 SendMessage
// carrying the cookie was lost or never sent, even though NN_PREINIT (which
// carries the same cookie) got through.
//
// It looks up the guest's QR2 session purely by source IP (see
// findGuestSessionByIP), finds that guest's group and its host, and pushes
// the cookie to the host through the same QR2 ClientMessage transport
// (SendClientMessage) the normal flow uses.
//
// Safety: this only ever targets the host of the guest's own group, found
// via server-side group bookkeeping - never a caller-supplied or otherwise
// arbitrary search ID - and only if that host's QR2 session is authenticated
// and its login is device-authenticated. If the real cookie message arrives
// (before this fires, or at any point while it's retrying the lookup), this
// skips the push entirely. Per the "don't log player IPs" requirement, no
// log line in this file includes an address - only cookies and profile IDs.
func NatnegCookieFallback(cookie uint32, guestAddr string) {
	if natnegCookieAlreadySent(cookie) {
		return
	}

	host, _, err := net.SplitHostPort(guestAddr)
	if err != nil {
		host = guestAddr
	}

	ip := net.ParseIP(host)
	if ip == nil {
		logging.Error(natnegFallbackModule, "Could not parse guest address for cookie", aurora.Cyan(strconv.FormatUint(uint64(cookie), 16)))
		return
	}

	start := time.Now()
	deadline := start.Add(natnegFallbackRetryDuration)

	for {
		if natnegCookieAlreadySent(cookie) {
			return
		}

		if guest := findGuestSessionByIP(ip); guest != nil {
			pushNatnegCookieFallback(cookie, guest, start)
			return
		}

		if time.Now().After(deadline) {
			logging.Notice(natnegFallbackModule, "Gave up looking for guest session for cookie",
				aurora.Cyan(strconv.FormatUint(uint64(cookie), 16)), "after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()))
			return
		}

		time.Sleep(natnegFallbackRetryInterval)
	}
}

// pushNatnegCookieFallback performs the actual safety-checked push once a
// candidate guest session has been found. It never logs a player address.
func pushNatnegCookieFallback(cookie uint32, guest *Session, start time.Time) {
	cookieHex := strconv.FormatUint(uint64(cookie), 16)

	mutex.Lock()
	var host *Session
	if group := guest.groupPointer; group != nil {
		host = group.server
	}

	if host == nil || host == guest {
		mutex.Unlock()
		logging.Notice(natnegFallbackModule, "Declined fallback cookie push", aurora.Cyan(cookieHex), "- no host in the group")
		return
	}

	if natnegSucceededBetween(host, guest) || natnegSucceededBetween(guest, host) {
		mutex.Unlock()
		logging.Notice(natnegFallbackModule, "Declined fallback cookie push", aurora.Cyan(cookieHex), "- the two are connected already")
		return
	}

	if !host.Authenticated {
		mutex.Unlock()
		logging.Notice(natnegFallbackModule, "Declined fallback cookie push", aurora.Cyan(cookieHex), "- host not authenticated")
		return
	}

	hostPid, ok := host.Data["dwc_pid"]
	if !ok || hostPid == "" {
		mutex.Unlock()
		logging.Notice(natnegFallbackModule, "Declined fallback cookie push", aurora.Cyan(cookieHex), "- no profile ID")
		return
	}

	searchID := host.SearchID
	hostLogin := host.login
	mutex.Unlock()

	if hostLogin == nil || !hostLogin.DeviceAuthenticated {
		logging.Notice(natnegFallbackModule, "Declined fallback cookie push", aurora.Cyan(cookieHex), "to", aurora.BrightCyan(hostPid), "- host not device-authenticated")
		return
	}

	// Re-check right before sending: a long-running retry loop could have
	// overlapped with the real message arriving.
	if natnegCookieAlreadySent(cookie) {
		return
	}

	message := []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(message[6:10], cookie)

	// senderIP is unused for NATNEG cookie messages (only consulted on the
	// DWC match-command branch of SendClientMessage), so pass "" rather than
	// a player address.
	go SendClientMessage("", searchID, message)

	logging.Notice(natnegFallbackModule, "Fallback cookie push", aurora.Cyan(cookieHex),
		"to", aurora.BrightCyan(hostPid), "after", aurora.Cyan(time.Since(start).Round(time.Millisecond).String()))
}
