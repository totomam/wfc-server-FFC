package main

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 38 item 1 (owner-approved): command and button use per server day, counts only. onInteraction counts each
// interaction by kind and a FIXED name: a command's name with its subcommand group and subcommand ("mod restore
// resolve"), a button's or form's custom-id prefix up to the first part that isn't a plain word ("rep:123:a" ->
// "rep", "lfb:on" -> "lfb:on"), so no match id, user id or typed text is kept. /help error (and /error) also count
// the code looked up: a code with fix steps or a 5-digit code as typed, anything else as "other".
//
// The counts are kept in memory and added to usage_daily every minute (tick) and at shutdown; a crash loses at most
// a minute of counts. No user id is ever held, not even in memory.

type usageState struct {
	mu sync.Mutex
	m  map[UsageKey]int
}

// countUsage adds one use of kind/name on today's server day.
func (b *Bot) countUsage(kind, name string) {
	if name == "" {
		return
	}
	if r := []rune(name); len(r) > usageMaxName {
		name = string(r[:usageMaxName])
	}
	k := UsageKey{Day: b.cfg().DayOf()(b.now()), Kind: kind, Name: name}
	b.usage.mu.Lock()
	if b.usage.m == nil {
		b.usage.m = map[UsageKey]int{}
	}
	b.usage.m[k]++
	b.usage.mu.Unlock()
}

// flushUsage writes the counts so far; on failure they are kept for the next flush.
func (b *Bot) flushUsage(ctx context.Context) {
	if b.store == nil {
		return
	}
	b.usage.mu.Lock()
	m := b.usage.m
	b.usage.m = nil
	b.usage.mu.Unlock()
	if len(m) == 0 {
		return
	}
	if err := b.store.AddUsage(ctx, m); err != nil {
		log.Printf("usage counts: %v (kept for the next try)", err)
		b.usage.mu.Lock()
		if b.usage.m == nil {
			b.usage.m = map[UsageKey]int{}
		}
		for k, n := range m {
			b.usage.m[k] += n
		}
		b.usage.mu.Unlock()
	}
}

// usageTick: every minute (tick).
func (b *Bot) usageTick() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b.flushUsage(ctx)
}

// countInteraction: called first in onInteraction (before /mod groups are unwrapped).
func (b *Bot) countInteraction(i *discordgo.InteractionCreate) {
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		b.countUsage(UsageCommand, CommandUsageName(i.ApplicationCommandData()))
	case discordgo.InteractionMessageComponent:
		b.countUsage(UsageButton, CustomIDKind(i.MessageComponentData().CustomID))
	case discordgo.InteractionModalSubmit:
		b.countUsage(UsageModal, CustomIDKind(i.ModalSubmitData().CustomID))
	}
}

// CommandUsageName: "name group sub" from the command's own option names (fixed by the command list; the values a
// player gives are never read).
func CommandUsageName(d discordgo.ApplicationCommandInteractionData) string {
	parts := []string{d.Name}
	opts := d.Options
	for depth := 0; depth < 2 && len(opts) == 1; depth++ {
		o := opts[0]
		if o.Type != discordgo.ApplicationCommandOptionSubCommand && o.Type != discordgo.ApplicationCommandOptionSubCommandGroup {
			break
		}
		parts = append(parts, o.Name)
		opts = o.Options
	}
	return strings.Join(parts, " ")
}

// CustomIDKind: the leading plain words of a custom id ("rep:123:a" -> "rep"; "lfb:tier:5" -> "lfb:tier"; at most
// three). A part with a digit or anything but letters, '_' and '-' ends it, so ids and typed values never get in.
//
// Batch 52 (bot audit R10): only ids that start with a prefix the bot routes are counted by name; anything else
// (a forged id) is "other", so made-up ids can't fill the usage table with new rows.
func CustomIDKind(id string) string {
	var out []string
	for _, p := range strings.Split(id, ":") {
		if len(out) == 3 || !plainWord(p) && !(len(out) == 0 && knownIDPrefix[p]) { // batch 148: x17, x57… have digits
			break
		}
		out = append(out, p)
	}
	if len(out) == 0 || !knownIDPrefix[out[0]] {
		return "other"
	}
	return strings.Join(out, ":")
}

// knownIDPrefix: the first word of every custom id the bot routes (onInteraction, route17b, onB17Button's x17).
var knownIDPrefix = map[string]bool{
	"rep": true, "mod": true, "trn": true, "tci": true, "forget": true, "hist": true, "xfer": true, "rrv": true,
	"ux": true, "ccx": true, "cch": true, "x17": true, "dns": true, "tl": true, "vivo": true, "vid": true, "lfb": true,
	"rematch": true, "score": true, "errmod": true, "lfbtier": true, "x57": true, "x58": true, "x59": true, "x60": true,
}

func plainWord(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// ErrorCodeUsageName: what a /help error lookup counts as: the code when the table has fix steps for it (or the
// 3DS form "003-xxxx"), a 5-digit code as typed (Nintendo's codes), else "other".
func ErrorCodeUsageName(table []ErrorEntry, typed string) string {
	code, _, ok := LookupErrorIn(table, typed)
	if ok && code != "" {
		return code
	}
	if len(code) == 5 {
		if _, err := strconv.Atoi(code); err == nil {
			return code
		}
	}
	return "other"
}
