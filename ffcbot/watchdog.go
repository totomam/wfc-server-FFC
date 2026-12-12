package main

import (
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Discord connection watchdog (batch 14, owner). discordgo reconnects by itself, but a gateway that hangs without
// an error (no heartbeat ACK, no event) would leave the bot silently deaf. When neither a heartbeat ACK nor any
// gateway event has arrived for watchdog_minutes (default 5; Discord ACKs a heartbeat every ~41 s), the bot logs
// it and exits with status 3, and systemd restarts it (deploy/ffcbot.service: Restart=on-failure, RestartSec=10).

const watchdogEvery = 30 * time.Second

type watchdogState struct {
	lastEvent atomic.Int64 // unix nanoseconds of the last gateway event
	exit      func(int)    // os.Exit; replaced in tests
}

// onGatewayEvent is registered for every gateway event (*discordgo.Event).
func (b *Bot) onGatewayEvent(_ *discordgo.Session, _ *discordgo.Event) {
	b.wd.lastEvent.Store(b.now().UnixNano())
}

// GatewayStale: whether the gateway has been silent for longer than limit at now. since = the latest sign of life
// (heartbeat ACK, event, or the watchdog's start when there was none yet).
func GatewayStale(now, start, lastAck, lastEvent time.Time, limit time.Duration) (stale bool, since time.Time) {
	since = start
	for _, t := range []time.Time{lastAck, lastEvent} {
		if t.After(since) {
			since = t
		}
	}
	return now.Sub(since) > limit, since
}

// watchdogCheck: one check; true when it exited (or would have: tests).
func (b *Bot) watchdogCheck(start time.Time, limit time.Duration) bool {
	b.s.RLock()
	ack := b.s.LastHeartbeatAck
	b.s.RUnlock()
	var ev time.Time
	if n := b.wd.lastEvent.Load(); n != 0 {
		ev = time.Unix(0, n)
	}
	stale, since := GatewayStale(b.now(), start, ack, ev, limit)
	if !stale {
		return false
	}
	log.Printf("watchdog: no Discord heartbeat ACK or gateway event since %s (over %v): exiting so systemd restarts the bot",
		since.UTC().Format(time.RFC3339), limit)
	exit := b.wd.exit
	if exit == nil {
		exit = os.Exit
	}
	exit(3)
	return true
}

// watchdog runs forever (main.go starts it after the gateway is open).
func (b *Bot) watchdog(limit time.Duration) {
	start := b.now()
	tk := time.NewTicker(watchdogEvery)
	defer tk.Stop()
	for range tk.C {
		if b.watchdogCheck(start, limit) {
			return
		}
	}
}
