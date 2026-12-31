package main

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// The private card with a link code turns into the "linked" answer by itself (batch 198): the bot remembers the last press on the
// card, and pollLinks edits the card with it when the game server says how the request ended. In memory only: after a restart, and
// once Discord's 15 minutes for a press are over, **Check again** still does it.

// cardEditFor: how long after a press Discord lets the bot edit the private card (15 minutes), with a little to spare.
const cardEditFor = 15*time.Minute - 10*time.Second

type linkCard struct {
	i        *discordgo.InteractionCreate // the last press on the card
	user, fc string
	request  int64
	at       time.Time
}

type linkCards struct {
	mu    sync.Mutex          // also held while a card is edited, so an older edit can't land on a newer one
	cards map[string]linkCard // by linkCardKey
	ended map[int64]time.Time // requests that are over: no card may say "waiting" for them any more
}

func linkCardKey(i *discordgo.InteractionCreate) string {
	if fromEphemeral(i) {
		return i.Message.ID
	}
	return "press " + i.ID // a new card: its message id comes with the next press
}

// showLinkCard puts text on the card of i and remembers it for c.request. false = that request is over (nothing was changed).
func (b *Bot) showLinkCard(i *discordgo.InteractionCreate, c linkCard, text string, comps []discordgo.MessageComponent) bool {
	l := &b.linkCards
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, over := l.ended[c.request]; over {
		return false
	}
	c.i, c.user, c.at = i, i.Member.User.ID, b.now()
	for k, o := range l.cards {
		if o.request == c.request || c.at.Sub(o.at) >= cardEditFor {
			delete(l.cards, k)
		}
	}
	if l.cards == nil {
		l.cards = map[string]linkCard{}
	}
	l.cards[linkCardKey(i)] = c
	b.editReplyComps(i, text, comps)
	return true
}

// dropLinkCard: the card of i shows something else from now on. Returns what it was.
func (b *Bot) dropLinkCard(i *discordgo.InteractionCreate) (linkCard, bool) {
	l := &b.linkCards
	l.mu.Lock()
	defer l.mu.Unlock()
	c, ok := l.cards[linkCardKey(i)]
	delete(l.cards, linkCardKey(i))
	return c, ok
}

// turnLinkCard: request r is over: its card says so, if there is one that can still be edited.
func (b *Bot) turnLinkCard(ctx context.Context, r LinkRequest, linked bool) {
	l := &b.linkCards
	l.mu.Lock()
	defer l.mu.Unlock()
	now := b.now()
	if l.ended == nil {
		l.ended = map[int64]time.Time{}
	}
	for id, at := range l.ended {
		if now.Sub(at) > time.Hour {
			delete(l.ended, id)
		}
	}
	l.ended[r.RequestID] = now
	for k, c := range l.cards {
		if c.request != r.RequestID {
			if pid, _ := codeVersion(c.fc); !linked || c.user != r.DiscordID || pid != r.ProfileID { // a newer code for the same game
				continue
			}
			l.ended[c.request] = now
		}
		delete(l.cards, k)
		if c.user != r.DiscordID || now.Sub(c.at) >= cardEditFor {
			continue
		}
		if linked {
			text, comps := b.linkedAnswer(ctx, c.user, r.ProfileID)
			b.editReplyComps(c.i, text, comps)
		} else {
			b.editReplyComps(c.i, LinkExpiredText, buttonRow(newCodeButton(c.user, c.fc)))
		}
	}
}

// The public "linked" post names the player, so Delete my data deletes it (batch 198). post: "channel/message", linkPostNone, or ”
// for a link from before the bot kept it.
const schemaLinkPost = `
ALTER TABLE link_requests ADD COLUMN IF NOT EXISTS post text NOT NULL DEFAULT '';
`

const linkPostNone = "-"

func (s *Store) SetLinkPost(ctx context.Context, request int64, post string) error {
	_, err := s.pool.Exec(ctx, `UPDATE link_requests SET post = $2 WHERE request_id = $1`, request, post)
	return err
}

// LinkPosts: the link post of each finished link of player id (request -> post).
func (s *Store) LinkPosts(ctx context.Context, id string) (map[int64]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT request_id, post FROM link_requests WHERE discord_id = $1 AND state = 'linked'`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var post string
		if err := rows.Scan(&id, &post); err != nil {
			return nil, err
		}
		out[id] = post
	}
	return out, rows.Err()
}

// dropLinkPosts (Delete my data) deletes user's link posts, before their rows get another name. false = there may be one left.
func (b *Bot) dropLinkPosts(ctx context.Context, user string) bool {
	if b.store == nil {
		return true // tests without a database
	}
	posts, err := b.store.LinkPosts(ctx, user)
	if err != nil {
		log.Printf("forget %s: link posts: %v", user, err)
		return false
	}
	all := true
	for request, post := range posts {
		if post == linkPostNone {
			continue
		}
		ch, msg, ok := strings.Cut(post, "/")
		if !ok {
			all = false
			continue
		}
		if err := b.s.ChannelMessageDelete(ch, msg); err != nil && !isUnknownMessage(err) {
			log.Printf("forget %s: link post: %v", user, err)
			all = false
			continue
		}
		if err := b.store.SetLinkPost(ctx, request, linkPostNone); err != nil {
			log.Printf("forget %s: link post: %v", user, err)
		}
	}
	return all
}

// linkedAnswer: the private "linked" card for user's game pid.
func (b *Bot) linkedAnswer(ctx context.Context, user string, pid uint32) (string, []discordgo.MessageComponent) {
	name := "Your game"
	ps, err := b.api.Profiles(ctx, user)
	if err != nil {
		log.Printf("linked card: profiles: %v", err)
	}
	for _, p := range ps {
		if p.ProfileID == pid {
			name = p.Name
		}
	}
	return b.linkedText(ctx, user, name), LinkedNextButtons(b.cfg().RatingModes)
}
