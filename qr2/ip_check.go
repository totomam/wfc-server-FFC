package qr2

import (
	"strings"
	"sync/atomic"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// QR2 session hijack guard (red team 2026-12-14 S1, batch 37). A QR2 session claims a profile with dwc_pid; the
// claim is checked against the public IP of that profile's GP (TCP) login. An exact match refuses real players
// behind carrier NAT (8 of 562 sessions in 30 days had a different UDP and TCP address, all 8 inside the same /24),
// so the check compares the /24 (IPv4; /64 for IPv6). config.xml <qr2IPCheck>:
//
//	off      nothing checked beyond qr2StrictIP (the old behaviour)
//	watch    (default) a claim from another /24 is allowed, but logged (profile id only, never an address) and
//	         counted: event "qr2_ip_check" (stored in events) and IPCheckCounts for the dashboard
//	enforce  such a claim is refused (and counted the same way)
//
// The owner's plan: watch first, then enforce once the counts show no real player is hit. qr2StrictIP (exact IP)
// still wins when it is on.

const (
	IPCheckOff     = "off"
	IPCheckWatch   = "watch"
	IPCheckEnforce = "enforce"
)

var (
	ipCheckMode = IPCheckWatch

	ipCheckWouldRefuse atomic.Int64 // watch: claims from another /24 that enforce would refuse
	ipCheckRefused     atomic.Int64 // enforce: claims refused
)

// ParseIPCheckMode: off, watch or enforce (any case, trimmed); anything else = watch, ok false.
func ParseIPCheckMode(s string) (mode string, ok bool) {
	switch m := strings.ToLower(strings.TrimSpace(s)); m {
	case IPCheckOff, IPCheckWatch, IPCheckEnforce:
		return m, true
	case "":
		return IPCheckWatch, true
	}
	return IPCheckWatch, false
}

// IPCheckCounts: claims from another /24 since the backend started: would_refuse (watch) and refused (enforce).
func IPCheckCounts() map[string]int64 {
	return map[string]int64{"would_refuse": ipCheckWouldRefuse.Load(), "refused": ipCheckRefused.Load(), "mode_" + ipCheckMode: 1}
}

// sameNetwork: a and b (addresses without port) share the IPv4 /24, or the IPv6 /64. Unparsable = false.
func sameNetwork(a, b string) bool { return common.SameNetwork(a, b) }

// ipCheckAllows decides a dwc_pid claim from udpIP for a profile whose GP login came from gpIP (both without port,
// already known to differ). false = refuse. Logs carry the profile id only.
func ipCheckAllows(moduleName string, pid string, udpIP, gpIP string) bool {
	if ipCheckMode == IPCheckOff {
		logging.Warn(moduleName, "UDP/GP public IP mismatch, allowing (qr2StrictIP is off): QR2:", aurora.Cyan(udpIP), "GP:", aurora.Cyan(gpIP))
		return true
	}
	if sameNetwork(udpIP, gpIP) {
		logging.Info(moduleName, "QR2 IP check: profile", aurora.Cyan(pid), "UDP and GP addresses differ inside one /24, allowed")
		return true
	}
	if ipCheckMode == IPCheckEnforce {
		n := ipCheckRefused.Add(1)
		logging.Warn(moduleName, "QR2 IP check: refused profile", aurora.Cyan(pid), "(QR2 and GP not in one /24);", aurora.Cyan(n), "refused since start")
		logging.Event("qr2_ip_check", map[string]any{"profile_id": pid, "mode": IPCheckEnforce, "action": "refused"})
		return false
	}
	n := ipCheckWouldRefuse.Add(1)
	logging.Warn(moduleName, "QR2 IP check (watch): would refuse profile", aurora.Cyan(pid), "(QR2 and GP not in one /24);", aurora.Cyan(n), "since start")
	logging.Event("qr2_ip_check", map[string]any{"profile_id": pid, "mode": IPCheckWatch, "action": "would_refuse"})
	return true
}
