# In-game UI icons

PNG files placed here are embedded in the bot and uploaded once as application emojis named `ffc_<key>`
(ui_icons.go, at start, only the missing ones). Each key works on its own: a key with a PNG gets its icon in the
bot's text, a key without one shows nothing (the text reads the same without it).

File name: `<key>.png`, a game icon (nearest-neighbour upscale, at most 128 px a side, under 256 KB, Discord's
emoji limit). The art is the game's own (like the vivo icons in `data/vivo`).

| Key | Meaning | File (source in the game's UI) |
| --- | --- | --- |
| ui_check | done, agreed, OK, linked, advances | none: the plain check mark ✓ (U+2713) as text, never uploaded (owner, 2026-12-15) |
| ui_cross | failed, cancelled, voided, not answering | ui_cross.png (red X button) |
| ui_warn | note, warning, dispute | ui_warn.png (the alert "!") |
| ui_info | hint | ui_info.png (the help "?") |
| ui_trophy | tournament champion, tournament win | ui_trophy.png (the gold star; the game has no trophy) |
| ui_crown | first place | none (words only) |
| ui_first | 1st place | ui_first.png (place 1) |
| ui_second | 2nd place, finalist | ui_second.png (place 2) |
| ui_third | 3rd place | ui_third.png (place 3) |
| ui_vs | versus, battle | ui_vs.png |
| ui_timer | deadline, time left, expired | ui_timer.png (the hourglass) |
| ui_star | highlight | ui_star.png (the gold star) |
| ui_up | rating up | ui_up.png |
| ui_down | rating down | ui_down.png |
| ui_friend | friend, friend code | none (words only) |
| ui_online | online | none (words only) |
| ui_lock | closed | ui_lock.png |
| ui_restore | restore, undo | ui_restore.png |
| ui_new | new player (under 10 rated matches) on the leaderboard and profile; "(new)" without it | ui_new.png (NEW) |

## Status icons

Before the status on the Skills page of `/vivo` ("Scare 50%") and before an ability that starts battles with a status
(More page). From paleo.gg, 32x32. The key belongs to the game's status number (vivo.go, statusIconKeys).

| Key | Status | File |
| --- | --- | --- |
| st_poison | Poison | st_poison.png |
| st_poison_gold | Poison, the stronger one | st_poison_gold.png |
| st_venom | Poison, the strongest | st_venom.png |
| st_ensleep | Sleep | st_ensleep.png |
| st_ensleep_gold | Sleep, the stronger one | st_ensleep_gold.png |
| st_scare | Scare | st_scare.png |
| st_scare_gold | Scare, the stronger one | st_scare_gold.png |
| st_enrage | Enrage | st_enrage.png |
| st_enrage_gold | Enrage, the stronger one | st_enrage_gold.png |
| st_confuse | Confusion | st_confuse.png |
| st_confuse_gold | Confusion, the stronger one | st_confuse_gold.png |
| st_excite | Excite | st_excite.png |
| st_excite_gold | Excite, the stronger one | st_excite_gold.png |
| st_counter | Counter | st_counter.png |
| st_counter_gold | Counter, the stronger one | st_counter_gold.png |
| st_enflame | Enflame | st_enflame.png |
| st_enflame_gold | Enflame, the stronger one | st_enflame_gold.png |
| st_harden | Harden | st_harden.png |
| st_harden_gold | Harden, the stronger one | st_harden_gold.png |
| st_quicken | Quicken | st_quicken.png |
| st_quicken_gold | Quicken, the stronger one | st_quicken_gold.png |
| st_charge | Charge | st_charge.png |

## Result-card banners

Not inline icons (unreadable at 22 px): uploaded as they are (160 px wide) as the application emojis `ffc_<key>`
and used only as the thumbnail of a final battle's result card, by their CDN URL
`https://cdn.discordapp.com/emojis/<id>.png` (result_card.go). Without the upload the card has no thumbnail.

| Key | Meaning | File |
| --- | --- | --- |
| card_win | a battle won (the game's Win banner) | card_win.png |
| card_draw | a battle drawn (the game's Draw banner) | card_draw.png |

The game's Lose banner is not used: public posts show the winner's side only.
