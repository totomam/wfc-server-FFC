package main

import (
	"context"
	"embed"
	"encoding/base64"
	"fmt"
	"log"
	"strings"
	"sync/atomic"

	"github.com/bwmarrin/discordgo"
)

// In-game UI icons (2026-12-14, ops): the game's own check, cross, warning, trophy, ... icons (from the
// decompilation) as application emojis, next to the vivo icons (vivo_emoji.go). Unlike those (all 13 or none), each
// key works on its own: a key whose PNG is embedded (data/ui/<key>.png, see data/ui/README.md) is uploaded at start
// as the application emoji "ffc_<key>" when missing; uiIcon(key) is then "<:ffc_ui_check:id>", else "" (nothing).
// The text around an icon reads the same without it (iconText, never a stray space). No Unicode emoji anywhere
// (emoji_policy.go). Channel and role names never carry icons (Discord can't show custom emojis there).

//go:embed data/ui
var uiArt embed.FS

// uiIconKeys: every UI icon key, in upload order. ui_check is a text glyph (uiTextIcons), never uploaded. The Win,
// Draw and Lose banners are not inline icons (unreadable at 22 px): they are the result cards' thumbnails
// (uiBannerKeys, result_card.go).
var uiIconKeys = []string{
	"ui_check", "ui_cross", "ui_warn", "ui_info", "ui_trophy", "ui_crown", "ui_first", "ui_second", "ui_third",
	"ui_vs", "ui_timer", "ui_star", "ui_up", "ui_down", "ui_friend", "ui_online", "ui_lock", "ui_restore", "ui_new",
	// The status icons of /vivo (statusIcon), from paleo.gg.
	"st_poison", "st_poison_gold", "st_venom", "st_ensleep", "st_ensleep_gold", "st_scare",
	"st_scare_gold", "st_enrage", "st_enrage_gold", "st_confuse", "st_confuse_gold", "st_excite",
	"st_excite_gold", "st_counter", "st_counter_gold", "st_enflame", "st_enflame_gold", "st_harden",
	"st_harden_gold", "st_quicken", "st_quicken_gold", "st_charge",
}

// uiTextIcons: keys shown as a plain text glyph instead of an uploaded picture (owner, 2026-12-15: a plain check
// mark, U+2713, the one non-ASCII mark allowed by the emoji policy). Always present; no upload.
var uiTextIcons = map[string]string{"ui_check": "\u2713"}

// uiBannerKeys: the result-card banners (data/ui/<key>.png, 160 px wide), uploaded as-is as the application emoji
// "ffc_<key>" and used only through their CDN URL (uiBannerURL), never inline.
var uiBannerKeys = []string{"card_win", "card_draw"}

// uiBannerSet: banner key -> application emoji id, for the banners that are uploaded (nil = none).
var uiBannerSet atomic.Pointer[map[string]string]

// uiBannerURL: the CDN URL of key's uploaded banner ("https://cdn.discordapp.com/emojis/<id>.png"), "" without it.
func uiBannerURL(key string) string {
	if p := uiBannerSet.Load(); p != nil {
		if id := (*p)[key]; id != "" {
			return "https://cdn.discordapp.com/emojis/" + id + ".png"
		}
	}
	return ""
}

// uiIconSet: key -> "<:ffc_ui_check:id>" for the icons that are uploaded (nil = none). Package-level because the
// render functions are pure (no *Bot).
var uiIconSet atomic.Pointer[map[string]string]

// uiIcon: the application-emoji text of key, or "" when that icon isn't uploaded (or the key is unknown).
func uiIcon(key string) string {
	if g, ok := uiTextIcons[key]; ok {
		return g
	}
	if p := uiIconSet.Load(); p != nil {
		return (*p)[key]
	}
	return ""
}

// iconText: text with key's icon in front ("<:ffc_ui_check:id> Agree"), or text alone without the icon.
func iconText(key, text string) string {
	if ic := uiIcon(key); ic != "" {
		if text == "" {
			return ic
		}
		return ic + " " + text
	}
	return text
}

// uiButtonLabel: a button label with key's text glyph in front ("✓ Agree"); Discord's button emoji must be a real
// emoji, so a text icon goes into the label. Uploaded icons go in the Emoji field instead (uiButtonEmoji): the
// label is left as is for them. At most 80 characters (label).
func uiButtonLabel(key, text string) string {
	if g, ok := uiTextIcons[key]; ok {
		return label(g + " " + text)
	}
	return label(text)
}

// uiButtonEmoji: key's icon for a button (Discord puts it before the label), nil without it.
func uiButtonEmoji(key string) *discordgo.ComponentEmoji {
	ic := uiIcon(key)
	if ic == "" {
		return nil
	}
	// "<:name:id>"
	parts := strings.Split(strings.Trim(ic, "<>"), ":")
	if len(parts) != 3 {
		return nil
	}
	return &discordgo.ComponentEmoji{Name: parts[1], ID: parts[2]}
}

// uiIconArt: the art of key (nil = none); the embedded files (a variable so tests can give art).
var uiIconArt = uiIconPNG

// uiIconPNG: the embedded art of key (nil when there is none yet).
func uiIconPNG(key string) []byte {
	raw, err := uiArt.ReadFile("data/ui/" + key + ".png")
	if err != nil {
		return nil
	}
	return raw
}

// prepareUIIcons (at start, in the background): every UI icon with embedded art, created as an application emoji
// when missing. Per key: a failure only leaves that key without its icon (logged).
func (b *Bot) prepareUIIcons(ctx context.Context) {
	appID := b.cfg().AppID
	var want []string
	banner := map[string]bool{}
	for _, k := range uiBannerKeys {
		banner[k] = true
	}
	for _, k := range append(append([]string{}, uiIconKeys...), uiBannerKeys...) {
		if _, text := uiTextIcons[k]; !text && uiIconArt(k) != nil {
			want = append(want, k)
		}
	}
	if b.s == nil || appID == "" || len(want) == 0 {
		return
	}
	list, err := b.s.ApplicationEmojis(appID, discordgo.WithContext(ctx))
	if err != nil {
		log.Printf("ui icons: can't list the application's emojis (%v); plain text without icons", err)
		return
	}
	have := map[string]string{}
	for _, e := range list {
		if e != nil && e.ID != "" {
			have[e.Name] = e.ID
		}
	}
	icons, banners := map[string]string{}, map[string]string{}
	created := 0
	for _, k := range want {
		name := "ffc_" + k
		id := have[name]
		if id == "" {
			img, err := uiIconArt(k), error(nil)
			if !banner[k] { // banners go up as they are (160 px wide); icons scaled up to 128 px by whole pixels
				img, err = scalePNG(k, img, 128)
			}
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
				log.Printf("ui icons: can't create %s (%v); that icon is left out", name, err)
				continue
			}
			created++
		}
		if banner[k] {
			banners[k] = id
		} else {
			icons[k] = "<:" + name + ":" + id + ">"
		}
	}
	uiIconSet.Store(&icons)
	uiBannerSet.Store(&banners)
	log.Printf("ui icons: %d of %d ready (%d created)", len(icons)+len(banners), len(want), created)
}

// iconPrefix: key's icon and a space, to put before a line; "" without the icon.
func iconPrefix(key string) string {
	if ic := uiIcon(key); ic != "" {
		return ic + " "
	}
	return ""
}
