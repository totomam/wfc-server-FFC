package api

import (
	"net"
	"net/http"
)

// adminLoopbackOnly (config.xml <adminLoopbackOnly>, default false): the admin routes (/api/ban, /api/unban,
// /api/kick and everything under /api/ffc/admin/) answer 404 unless the TCP peer is a loopback address. The check
// uses RemoteAddr only; X-Forwarded-For and friends are never read, so a client cannot talk its way in. Reach the
// admin API through an SSH tunnel (ssh -L 8080:127.0.0.1:80 host). A reverse proxy running on the same host makes
// every request look like loopback: do not combine the two without the proxy blocking /api/ban, /api/unban,
// /api/kick and /api/ffc/admin/.
var adminLoopbackOnly bool

func isLoopbackAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() // 127.0.0.0/8, ::1, ::ffff:127.x
}

// adminGuard wraps an admin-secret route.
func adminGuard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if adminLoopbackOnly && !isLoopbackAddr(r.RemoteAddr) {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}
}

// loopbackOnly wraps a route that only processes on this host may use, whatever adminLoopbackOnly says. Owner
// decision 2026-12-12: /api/groups lists the players in each open room with their in-game names, profile ids and
// friend codes, so it is not public; the Discord bot (same host) still reads it. Others get 404, like adminGuard.
func loopbackOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackAddr(r.RemoteAddr) {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}
}
