// Package ffclockdown is the emergency "known consoles only" switch (ops 2026-12-05, research item A8).
//
// While it is on, NAS login admits only consoles (NAS user id) that already have a profile on this server; a
// console the server has never seen gets the generic NAS login refusal and a WARN log line. Players who already
// play are unaffected, including a known console logging in with a different save. It is meant for an abuse wave
// (mass new accounts), not normal operation: new players cannot join while it is on.
//
// The starting value is config.xml <lockdownNewConsoles> (default false), read when the backend starts. An admin
// can flip it live with POST /api/ffc/admin/lockdown {"enabled": true|false}; a live change lasts until the next
// backend start, which goes back to the config.xml value.
package ffclockdown

import "sync/atomic"

var on atomic.Bool

// Set turns the lockdown on or off.
func Set(enabled bool) { on.Store(enabled) }

// Enabled reports whether the lockdown is on.
func Enabled() bool { return on.Load() }
