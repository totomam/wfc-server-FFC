package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// The game's icons as application emojis (batch 25): the 7 stat icons (rank, LP, Atk, Def, Acc, Spd, crit) and the 6
// element icons are uploaded once as emojis of the bot's application ("ffc_lp", "ffc_fire", ...), so /vivo shows the
// game's own pictures. At start (in the background): list the application's emojis, create only the missing ones
// (idempotent), keep their ids in memory and in meta (vivo_emojis, "name=id,..."), log the result. If listing or a
// creation fails (no permission, Discord down), /vivo uses the plain words instead (LP, Atk, Def, Acc, Spd, Rank,
// the element; batch 26: no Unicode emoji): the card always works. All or nothing: the emojis are used only when all 13 exist.

const metaVivoEmojis = "vivo_emojis"

// vivoIconKeys: icon key -> embedded file.
var vivoIconKeys = map[string]string{
	"rank": "stat_rank", "lp": "stat_lp", "atk": "stat_atk", "def": "stat_def", "acc": "stat_acc", "spd": "stat_spd",
	"crit": "stat_crit",
	"fire": "element_fire", "air": "element_air", "earth": "element_earth", "water": "element_water",
	"neutral": "element_neutral", "legendary": "element_legendary",
}

// vivoIconFallback: the label used without the emojis: none (batch 26, owner: "No emojis, they are cringe. Use only
// in game elements"): every icon already sits next to its word (LP, Atk, Rank, the element), so the word stands alone.
var vivoIconFallback = map[string]string{}

// VivoIcons: icon key -> "<:ffc_lp:id>"; nil or incomplete = the plain labels.
type VivoIcons map[string]string

// Icon: the emoji of key, else its plain label (may be "").
func (ic VivoIcons) Icon(key string) string {
	if len(ic) == len(vivoIconKeys) {
		if e := ic[key]; e != "" {
			return e
		}
	}
	return vivoIconFallback[key]
}

// vivoEmojiName: the application emoji's name for an icon key.
func vivoEmojiName(key string) string { return "ffc_" + key }

// vivoIcons: the emojis in use (nil = plain labels).
func (b *Bot) vivoIcons() VivoIcons {
	if p := b.vivoEmoji.Load(); p != nil {
		return *p
	}
	return nil
}

// prepareVivoEmojis (at start, in the background): the 13 icon emojis, created when missing. Failures are logged;
// the card then uses plain labels.
func (b *Bot) prepareVivoEmojis(ctx context.Context) {
	appID := b.cfg().AppID
	if b.s == nil || appID == "" {
		return
	}
	list, err := b.s.ApplicationEmojis(appID, discordgo.WithContext(ctx))
	if err != nil {
		log.Printf("vivo emojis: can't list the application's emojis (%v); /vivo uses plain labels", err)
		return
	}
	have := map[string]string{}
	for _, e := range list {
		if e != nil && e.ID != "" {
			have[e.Name] = e.ID
		}
	}
	keys := make([]string, 0, len(vivoIconKeys))
	for k := range vivoIconKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	icons := VivoIcons{}
	var ids []string
	created := 0
	for _, k := range keys {
		name := vivoEmojiName(k)
		id := have[name]
		if id == "" {
			img, err := scaledPNG("data/vivo/icons/"+vivoIconKeys[k]+".png", 128)
			if err == nil {
				var e *discordgo.Emoji
				e, err = b.s.ApplicationEmojiCreate(appID, &discordgo.EmojiParams{Name: name,
					Image: "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)}, discordgo.WithContext(ctx))
				if err == nil && (e == nil || e.ID == "") {
					err = fmt.Errorf("no id returned")
				}
				if err == nil {
					id = e.ID
				}
			}
			if err != nil {
				log.Printf("vivo emojis: can't create %s (%v); /vivo uses plain labels", name, err)
				return
			}
			created++
		}
		icons[k] = "<:" + name + ":" + id + ">"
		ids = append(ids, name+"="+id)
	}
	b.vivoEmoji.Store(&icons)
	if b.store != nil {
		if err := b.store.SetMeta(ctx, metaVivoEmojis, strings.Join(ids, ",")); err != nil {
			log.Printf("vivo emojis: saving the ids: %v", err)
		}
	}
	log.Printf("vivo emojis: %d ready (%d created)", len(icons), created)
}
