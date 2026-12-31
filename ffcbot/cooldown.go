package main

import (
	"fmt"
	"sync"
	"time"
)

// Per-user cooldowns on the commands that answer publicly (batch 16, owner): one use per CooldownEvery per user per
// command; a use inside that time gets a private "try again in N s" instead. In memory only (a restart forgets
// them), nothing stored.

const CooldownEvery = 10 * time.Second

// cooldownCommands: the public-answer commands with a cooldown.
var cooldownCommands = map[string]bool{"code": true, "crosscode": true, "dns": true, "profile": true, "leaderboard": true, "h2h": true,
	"tierlist": true, // batch 22
	"vivo":     true} // batch 25

type cooldowns struct {
	mu   sync.Mutex
	last map[string]time.Time // "<user>:<command>" -> last allowed use
}

// Allow records a use of command by user at now; wait > 0 means it came too soon (nothing recorded).
func (c *cooldowns) Allow(user, command string, now time.Time) (wait time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last = map[string]time.Time{}
	}
	key := user + ":" + command
	if at, ok := c.last[key]; ok && now.Sub(at) < CooldownEvery && !now.Before(at) {
		return CooldownEvery - now.Sub(at)
	}
	if len(c.last) > 5000 {
		for k, at := range c.last {
			if now.Sub(at) >= CooldownEvery {
				delete(c.last, k)
			}
		}
	}
	c.last[key] = now
	return 0
}

// Reset forgets every cooldown (tests).
func (c *cooldowns) Reset() {
	c.mu.Lock()
	c.last = nil
	c.mu.Unlock()
}

// CooldownText: the private answer to a use inside the cooldown.
func CooldownText(command string, wait time.Duration) string {
	s := int((wait + time.Second - 1) / time.Second)
	if s < 1 {
		s = 1
	}
	return fmt.Sprintf("You just used /%s. Try again in %d s.", command, s)
}
