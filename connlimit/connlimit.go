// Package connlimit caps concurrent connections per (server, client IP) pair for the game TCP ports (code audit
// of release 2dcfbc3, tier 1 item 4: main.go's frontendListen/handleConnection, which serve serverbrowser, gpcm,
// gpsp and gamestats). It is deliberately its own small package, with no dependency on config.xml or anything
// else - package main can't be unit-tested here (it panics on init without a live config.xml present), so this
// logic lives somewhere that can be.
package connlimit

import "sync"

// MaxPerIP caps concurrent connections per (server, IP) - not a single cap across every server, since one real
// client normally holds one connection to each of the four game ports at once. Generous enough for several
// consoles sharing one IP (carrier-grade NAT, a hotspot) to each be mid-match at the same time.
const MaxPerIP = 8

// MaxPerServer caps the connections of all addresses together to one server, far above any number of players here.
const MaxPerServer = 1000

var (
	mu     sync.Mutex
	counts = map[string]map[string]int{} // server -> client IP -> active connection count
	totals = map[string]int{}            // server -> active connection count
)

// Acquire reports whether ip may open one more connection to server, and reserves the slot if so. The caller
// must call Release(server, ip) exactly once, later, if and only if Acquire returned true.
func Acquire(server, ip string) bool {
	mu.Lock()
	defer mu.Unlock()

	byIP := counts[server]
	if byIP == nil {
		byIP = map[string]int{}
		counts[server] = byIP
	}
	if byIP[ip] >= MaxPerIP || totals[server] >= MaxPerServer {
		return false
	}
	byIP[ip]++
	totals[server]++
	return true
}

// Full reports whether server has reached MaxPerServer.
func Full(server string) bool {
	mu.Lock()
	defer mu.Unlock()
	return totals[server] >= MaxPerServer
}

// Release gives back one previously Acquire'd slot for (server, ip).
func Release(server, ip string) {
	mu.Lock()
	defer mu.Unlock()

	byIP := counts[server]
	if byIP == nil {
		return
	}
	if byIP[ip] > 0 && totals[server] > 0 {
		totals[server]--
	}
	byIP[ip]--
	if byIP[ip] <= 0 {
		delete(byIP, ip)
	}
}

// Count returns the current active connection count for (server, ip). For tests and diagnostics only.
func Count(server, ip string) int {
	mu.Lock()
	defer mu.Unlock()
	return counts[server][ip]
}
