package relay

import (
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 187: a player whose opponent switched off or left without a goodbye looked at a frozen battle until their own console gave up,
// 20 s later. The leaver's login (GPCM) connection closes at that same moment. So when a console is silent and its login closed as it
// fell silent, the relay ends the match for the other one. One sign alone never does: a login can close while the battle goes on, and
// a console with bad Wi-Fi may come back.

const (
	leftAfter = 3 * time.Second // this long silent
	leftSlack = time.Second     // the console's last packets may arrive this long after its login closed
)

// LoginClosed tells the relay that a player's login connection has closed. r may be nil (no relay).
func (r *Relay) LoginClosed(pid uint32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for p := range r.active {
		if p.bot != nil {
			continue // the bot notices by itself, and nobody waits
		}
		switch pid {
		case p.pidA:
			p.loginClosed[0] = time.Now()
		case p.pidB:
			p.loginClosed[1] = time.Now()
		}
	}
}

// endLeft ends p for the player who is still there once the other one has left. Under the lock.
func (r *Relay) endLeft(p *pair, now time.Time, out *[]outPacket) {
	a, b := p.links[0], p.links[1]
	if a == nil || b == nil || a.dead || b.dead {
		return
	}
	for i, l := range p.links {
		if at := p.loginClosed[i]; !at.IsZero() && l.lastSeen.After(at.Add(leftSlack)) {
			p.loginClosed[i] = time.Time{} // it plays on without its login
		}
	}
	gone := 0
	if p.loginClosed[0].IsZero() {
		gone = 1
	}
	if p.loginClosed[gone].IsZero() || !p.loginClosed[1-gone].IsZero() || now.Sub(p.links[gone].lastSeen) < leftAfter ||
		ffcmatch.GetConfig().RelayLeftOff {
		return
	}
	pid := p.pidA
	if gone == 1 {
		pid = p.pidB
	}
	logging.Notice("RELAY", aurora.Cyan(pid), "left (login closed, silent for", now.Sub(p.links[gone].lastSeen).Round(100*time.Millisecond).String()+"): the match ends for the other player")
	p.links[gone].closedWhy(out, "left")
}
