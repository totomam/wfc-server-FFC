package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"
)

// Lost friend codes in a server without a Mod dashboard (batch 198): one note for the mods per request, with its Review button, as
// open scores have. Looked at with every dashboardTick, and when the dashboard is turned off.

// metaRestoreNotes: + guild: the requests a note was posted for ("" while the server has a dashboard).
const metaRestoreNotes = "restore_notes:"

// RestoreNoteText: the note; like the dashboard it leaves out the name the player typed.
func RestoreNoteText(r RestoreReview) string {
	return fmt.Sprintf("A player lost their friend code (new save) · request `%s` · %s", refText(r.ID), ts(r.CreatedAt, "R"))
}

func (b *Bot) restoreNotes() {
	b.dash.run.Lock() // one at a time, and not while a dashboard is turned off
	defer b.dash.run.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var to []GuildConfig
	for _, g := range b.guildList() {
		ch, err := b.store.Meta(ctx, "dashboard_channel:"+g.GuildID)
		switch {
		case err != nil:
		case ch != "":
			if len(b.metaList(ctx, metaRestoreNotes+g.GuildID)) > 0 {
				_ = b.setMetaList(ctx, metaRestoreNotes+g.GuildID, nil) // its dashboard shows them; off again: a new note
			}
		case g.ModQueueChannel != "":
			to = append(to, g)
		}
	}
	if len(to) == 0 {
		return
	}
	rs, err := b.api.RestoreReviews(ctx, restoreReviewsShown)
	if err != nil {
		if !notOffered(err) {
			log.Printf("restore notes: %v", err)
		}
		return
	}
	for _, g := range to {
		key := metaRestoreNotes + g.GuildID
		if _, err := b.store.Meta(ctx, key); err != nil {
			continue // what was posted isn't known
		}
		was := b.metaList(ctx, key)
		var open []string
		for _, r := range slices.Backward(rs) { // oldest first
			if !slices.Contains(was, refText(r.ID)) {
				if _, err := b.sendTo(g.ModQueueChannel, RestoreNoteText(r), RestoreListButtons([]RestoreReview{r}), nil); err != nil {
					log.Printf("restore note %s in %s: %v", refText(r.ID), g.GuildID, err)
					continue // again at the next look
				}
				if err := b.setMetaList(ctx, key, append(append(slices.Clone(was), open...), refText(r.ID))); err != nil { // at once: never twice
					log.Printf("restore notes of %s: %v", g.GuildID, err)
				}
			}
			open = append(open, refText(r.ID))
		}
		if slices.ContainsFunc(was, func(id string) bool { return !slices.Contains(open, id) }) { // without the closed ones
			_ = b.setMetaList(ctx, key, open)
		}
	}
}
