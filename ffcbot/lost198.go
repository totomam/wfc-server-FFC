package main

import (
	"context"
	"log"
	"strings"
	"time"
)

// What the bot lost in a server, on its Mod dashboard (batch 198): a deleted channel, a permission it needs in one, a role it
// can't give. One line each with how to fix it, and **Check the setup**; together they count as one thing. Read at most every
// dashCheckEvery, and again after a setup change or a look at the setup, so it goes when it is fixed. What a server may simply not
// want to give (battle pings, Discord events) is only in the setup answer (setup_check.go).

// metaSetupLost: + guild: the settings whose channel was gone when the bot posted there (forgetChannelIfGone clears the setting).
const metaSetupLost = "setup_lost:"

// setupCheck: what the last look at a server found.
type setupCheck struct {
	at    time.Time
	notes []string
}

// noteLost keeps in mind that the channel behind the meta key was gone.
func (b *Bot) noteLost(ctx context.Context, key string) {
	if b.store == nil {
		return
	}
	for k, m := range setupMeta {
		if guild, ok := strings.CutPrefix(key, m[0]); ok {
			if err := b.setMetaList(ctx, metaSetupLost+guild, append(b.metaList(ctx, metaSetupLost+guild), k)); err != nil {
				log.Printf("lost channel %s: %v", key, err)
			}
			b.forgetSetupCheck(guild)
			return
		}
	}
}

// forgetSetupCheck: guild's setup is looked at again with the next refresh of its dashboard, soon.
func (b *Bot) forgetSetupCheck(guild string) {
	b.dash.mu.Lock()
	delete(b.dash.setup, guild)
	b.dash.mu.Unlock()
	b.pokeDashboard()
}

// setupFound keeps what a look at guild found (v nil: Discord didn't answer, what was known stays).
func (b *Bot) setupFound(guild string, v *serverView, notes []string) []string {
	b.dash.mu.Lock()
	defer b.dash.mu.Unlock()
	if v == nil {
		notes = b.dash.setup[guild].notes
	}
	if b.dash.setup == nil {
		b.dash.setup = map[string]setupCheck{}
	}
	b.dash.setup[guild] = setupCheck{b.now(), notes}
	return notes
}

// lostIn: the lines for g's dashboard.
func (b *Bot) lostIn(ctx context.Context, g *GuildConfig) []string {
	b.dash.mu.Lock()
	last, ok := b.dash.setup[g.GuildID]
	b.dash.mu.Unlock()
	if ok && b.now().Sub(last.at) < dashCheckEvery {
		return last.notes
	}
	v := b.viewServer(g.GuildID, b.botUserID(nil))
	return b.setupFound(g.GuildID, v, b.lostLines(ctx, g, v, b.createState(ctx, g)))
}

// lostLines: what v shows of it.
func (b *Bot) lostLines(ctx context.Context, g *GuildConfig, v *serverView, cur map[string]string) []string {
	if v == nil {
		return nil
	}
	notes := v.lostNotes(cur, b.metaList(ctx, metaSetupLost+g.GuildID))
	if n := v.roleNote(b.givenRoles(ctx, g.GuildID)); n != "" {
		notes = append(notes, n)
	}
	for k, n := range notes {
		notes[k] = strings.ToUpper(n[:1]) + n[1:]
	}
	return notes
}
