package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Batch 25 database tests (FFCBOT_TEST_PG): /vivo shows the tier the mods set (not the JSON's), on the public card
// and after a Rank select; the icon emoji ids are kept in meta.

func TestBatch25VivoTierPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	clearTiers(t, s)
	b.cool.Reset()
	mod := member(testMod, testModRole)
	// Not listed: the card says so.
	b.onInteraction(b.s, slash(testMain, member("1"), "vivo", strOpt("name", "Blitzigon")))
	if out := g.out21(); !strings.Contains(out, `"description":"Not on the tier list · Air · Mid-Range / Large`) || strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// A mod sets it (the JSON says B): the card follows the list, with the note.
	b.onInteraction(b.s, slash(testOff, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "blitzigon"), strOpt("tier", "S+"), strOpt("note", "Acc support"))))
	g.take21()
	b.onInteraction(b.s, slash(testMain, member("2"), "vivo", strOpt("name", "blitzigon")))
	if out := g.out21(); !strings.Contains(out, `"description":"**S+** tier · Air`) || !strings.Contains(out, `-# Tier note: Acc support`) {
		t.Fatal(out)
	}
	// A Rank select on the public card turns it to rank 5, still with the tier.
	b.onInteraction(b.s, selectMenu(testMain, member("3"), "vivo:rank:159:20:gold", false, "5"))
	if out := g.out21(); !strings.Contains(out, `"type":7`) || strings.Contains(out, `"flags":64`) || !strings.Contains(out, "**S+** tier") || !strings.Contains(out, "**Rank 5** · Gold fossil") {
		t.Fatal(out)
	}
	// Removed: not on the list again.
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-remove", strOpt("vivosaur", "Blitzigon"))))
	g.take21()
	b.onInteraction(b.s, slash(testMain, member("4"), "vivo", strOpt("name", "Blitzigon")))
	if out := g.out21(); !strings.Contains(out, "Not on the tier list") {
		t.Fatal(out)
	}
	noDMs(t, g.calls21())
}

func TestBatch25EmojiMetaPostgres(t *testing.T) {
	b, _, _, s := b21Bot(t)
	ctx := context.Background()
	_, _ = s.pool.Exec(ctx, "DELETE FROM meta WHERE key = $1", metaVivoEmojis)
	t.Cleanup(func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM meta WHERE key = $1", metaVivoEmojis) })
	fe := &emojiDiscord{list: `{"items":[{"id":"501","name":"ffc_lp"}]}`}
	b.s.Client = &http.Client{Transport: fe, Timeout: 5 * time.Second}
	b.s.MaxRestRetries = 0
	cfg := *b.cfg()
	cfg.AppID = "777"
	b.cfgp.Store(&cfg)
	b.prepareVivoEmojis(ctx)
	v, err := s.Meta(ctx, metaVivoEmojis)
	if err != nil || !strings.Contains(v, "ffc_lp=501") || strings.Count(v, "=") != 13 || len(fe.created) != 12 {
		t.Fatal(v, err, fe.created)
	}
	// Refused: nothing changes in meta.
	b.s.Client = &http.Client{Transport: &emojiDiscord{}}
	b.vivoEmoji.Store(nil)
	b.prepareVivoEmojis(ctx)
	if v2, _ := s.Meta(ctx, metaVivoEmojis); v2 != v || b.vivoIcons() != nil {
		t.Fatal(v2)
	}
}
