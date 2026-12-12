// Command ffcbot is the FFC Discord bot: /link, battle reports with confirmation buttons, Elo leaderboard, level
// roles. It reads the game server through its loopback bot API (wwfc api/ffc_bot.go) and keeps its own state in its
// own Postgres database. See README.md.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
)

func main() {
	cfgPath := flag.String("config", "/etc/ffc/ffcbot.json", "config file")
	check := flag.Bool("check", false, "validate the config and secrets, connect to the database, then exit (no Discord connection)")
	flag.Parse()
	log.SetFlags(0) // journald adds timestamps

	cfg, err := LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	RankXP = cfg.RankTable()
	token, err := readSecret("discord-token", cfg.TokenFile)
	if err != nil {
		log.Fatalf("token: %v", err)
	}
	key, err := readSecret("bot-api-key", cfg.APIKeyFile)
	if err != nil {
		log.Fatalf("api key: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	store, err := OpenStore(ctx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer store.Close()
	if *check {
		log.Printf("config ok: %d guild(s), database ok, token and API key present", len(cfg.Guilds))
		return
	}

	s, err := discordgo.New("Bot " + token)
	if err != nil {
		log.Fatalf("discord: %v", err)
	}
	s.Identify.Intents = discordgo.IntentsGuilds // no privileged intents
	s.StateEnabled = true
	b := &Bot{cfgPath: *cfgPath, s: s, api: NewServerAPI(cfg.APIBase, key), store: store, now: time.Now, names: map[string]nameEntry{}}
	b.cfgp.Store(cfg)
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
	b.reloadGuilds(rctx)
	rcancel()
	s.AddHandler(func(_ *discordgo.Session, rl *discordgo.RateLimit) {
		log.Printf("discord rate limit on %s: retry after %v", rl.URL, rl.RetryAfter)
	})
	s.AddHandler(b.onReady)
	s.AddHandler(b.onGuildCreate)
	s.AddHandler(b.onInteraction)
	s.AddHandler(b.onGatewayEvent) // batch 14: watchdog.go
	if err := s.Open(); err != nil {
		log.Fatalf("discord connect: %v", err)
	}
	defer s.Close()

	b.startupMessage()
	go b.loop(pollBattlesEvery, b.pollBattles)
	go b.loop(pollLinksEvery, b.pollLinks)
	go b.loop(tickEvery, b.tick)
	go b.loop(rankSyncEvery, b.syncRanks)
	go b.loop(statusEvery, b.statusTick) // batch 14: status.go
	go b.watchdog(cfg.Watchdog())        // batch 14: watchdog.go

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for s := range sig {
		if s == syscall.SIGHUP {
			b.reloadConfig()
			continue
		}
		break
	}
	log.Printf("stopping")
}
