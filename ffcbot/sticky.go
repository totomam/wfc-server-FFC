package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Sticky messages (batch 19, owner: "Why not just keep those messages at the bottom always"). The Get-started panel
// (panel.go) and every server's looking-for-battle board (lfb.go) stay the LAST message of their channel:
//   - Every channel post of the bot goes through postMessage (and the public interaction answers through replyPublic
//     and defer_), which calls stickyPosted. A post in a channel that holds a sticky message marks that channel.
//   - stickyDue (every stickyPollEvery, main.go) moves a marked channel's sticky messages once no other bot post came
//     there for stickyQuiet, and at most once per stickyEvery per channel (the last move's time is a meta row,
//     sticky_moved:<channel>, so a restart keeps the limit). A move posts a fresh copy (the board renders the current
//     list, the panel is the same message), stores the new id, THEN deletes the old copy: a failed delete leaves a
//     duplicate rather than nothing, and the old id is kept in sticky_old:<channel> to be deleted at the next move.
//   - Before moving, GET channel's last_message_id says whether the sticky message is already last (then nothing
//     happens). On start the bot does that check once for every sticky channel, which also catches a member's
//     message below it (members can only post there if an admin changed the channel's overwrites; their messages
//     aren't seen otherwise: no gateway message events, no privileged intents).
//   - Neither message is pinned any more (deleting the bot's own old copy needs no Manage Messages); a pin made
//     earlier goes away with the old copy. The re-posted board never pings (allowed_mentions empty); the role ping
//     is only the separate "is looking" post, which is itself one of the posts that move the board.

const (
	stickyQuiet     = 60 * time.Second // no other bot post in the channel for this long before the move
	stickyEvery     = 60 * time.Second // at most one move per channel in this time
	stickyPollEvery = 5 * time.Second  // how often stickyDue looks at the marked channels (main.go)
	metaStickyMoved = "sticky_moved:"  // + channel id: unix time of the last move
	metaStickyOld   = "sticky_old:"    // + channel id: old copies whose delete failed (comma-separated ids)
)

// stickyState: the channels waiting for a move (in memory; the start-up check covers a restart).
type stickyState struct {
	mu      sync.Mutex
	dirty   map[string]time.Time // channel -> time of the last bot post there
	started bool                 // the start-up check ran
	fresh   map[string]bool      // batch 198: channels whose mod dashboard is posted again even when it is the last message
	runMu   sync.Mutex           // one stickyLoop at a time
	// chans (batch 52, bot audit UX-14): the channels that hold a sticky message, read at chansAt (wall clock);
	// nil = read them again. Was: about 6 meta reads per server on every bot post.
	chans   map[string]bool
	chansAt time.Time
}

// stickyChansTTL: how long the cached set of sticky channels is used (batch 52, bot audit UX-14); a setup that
// changes a sticky channel clears it at once (stickyChannelsChanged).
const stickyChansTTL = 2 * time.Minute

// stickyRef: one sticky message.
type stickyRef struct {
	board   bool // the looking-for-battle board (false: the Get-started panel)
	dash    bool // batch 29: the mod dashboard (kept at the bottom of #mod)
	guildID string
	channel string
	msgID   string
}

// postMessage posts a message in a channel (every bot post goes through here, except the sticky messages
// themselves); a channel that holds a sticky message is marked for a move.
func (b *Bot) postMessage(ch string, m *discordgo.MessageSend) (*discordgo.Message, error) {
	msg, err := b.s.ChannelMessageSendComplex(ch, m)
	if err == nil {
		b.stickyPosted(ch)
	}
	return msg, err
}

// stickyRefs: every sticky message the meta table knows (every server's panel and board; batch 21: the panel was
// the main server's only). ch != "": only those in that channel.
func (b *Bot) stickyRefs(ctx context.Context, ch string) []stickyRef {
	var out []stickyRef
	if kv := b.uxKV(); kv != nil {
		for _, g := range b.guildList() { // batch 21: every server's panel
			if c, _ := kv.Meta(ctx, metaPanelChannel+g.GuildID); c != "" && (ch == "" || c == ch) {
				id, _ := kv.Meta(ctx, metaPanelMsg+g.GuildID)
				out = append(out, stickyRef{guildID: g.GuildID, channel: c, msgID: id})
			}
		}
	}
	if b.store != nil {
		for _, g := range b.guildList() {
			if c, _ := b.store.Meta(ctx, "lfb_channel:"+g.GuildID); c != "" && (ch == "" || c == ch) {
				id, _ := b.store.Meta(ctx, "lfb_msg:"+g.GuildID)
				out = append(out, stickyRef{board: true, guildID: g.GuildID, channel: c, msgID: id})
			}
			// Batch 29: the mod dashboard is the sticky message of #mod (disputes and mod-log lines post there).
			if c, _ := b.store.Meta(ctx, "dashboard_channel:"+g.GuildID); c != "" && (ch == "" || c == ch) {
				id, _ := b.store.Meta(ctx, "dashboard_msg:"+g.GuildID)
				out = append(out, stickyRef{dash: true, guildID: g.GuildID, channel: c, msgID: id})
			}
		}
	}
	return out
}

// stickyPosted: the bot posted in ch; a sticky message there is moved after stickyQuiet without another post.
func (b *Bot) stickyPosted(ch string) {
	if ch == "" {
		return
	}
	if !b.isStickyChannel(ch) { // batch 52 (bot audit UX-14): from the cached set, not ~6 queries per server
		return
	}
	b.stickyMark(ch, b.now())
}

// isStickyChannel: ch holds a sticky message (the cached set, read again after stickyChansTTL). Batch 52.
func (b *Bot) isStickyChannel(ch string) bool {
	b.sticky.mu.Lock()
	if b.sticky.chans != nil && time.Since(b.sticky.chansAt) < stickyChansTTL {
		ok := b.sticky.chans[ch]
		b.sticky.mu.Unlock()
		return ok
	}
	b.sticky.mu.Unlock()
	ctx, cancel := b.ctx()
	defer cancel()
	set := map[string]bool{}
	for _, r := range b.stickyRefs(ctx, "") {
		set[r.channel] = true
	}
	b.sticky.mu.Lock()
	b.sticky.chans, b.sticky.chansAt = set, time.Now()
	b.sticky.mu.Unlock()
	return set[ch]
}

// stickyChannelsChanged: a sticky channel was set or changed; the cached set is read again (batch 52, UX-14).
func (b *Bot) stickyChannelsChanged() {
	b.sticky.mu.Lock()
	b.sticky.chans = nil
	b.sticky.mu.Unlock()
}

func (b *Bot) stickyMark(ch string, at time.Time) {
	b.sticky.mu.Lock()
	defer b.sticky.mu.Unlock()
	if b.sticky.dirty == nil {
		b.sticky.dirty = map[string]time.Time{}
	}
	b.sticky.dirty[ch] = at
}

// stickyFresh marks ch for a move of its mod dashboard that also happens when the dashboard is the last message already: an edit
// doesn't make the channel unread, a new post does (batch 198).
func (b *Bot) stickyFresh(ch string, at time.Time) {
	b.stickyMark(ch, at)
	b.sticky.mu.Lock()
	defer b.sticky.mu.Unlock()
	if b.sticky.fresh == nil {
		b.sticky.fresh = map[string]bool{}
	}
	b.sticky.fresh[ch] = true
}

// stickyLoop (every stickyPollEvery, main.go): the start-up check once, then the due moves.
func (b *Bot) stickyLoop() {
	b.sticky.mu.Lock()
	first := !b.sticky.started
	b.sticky.started = true
	b.sticky.mu.Unlock()
	if first {
		b.stickyStartup()
	}
	b.stickyDue()
}

// stickyStartup: every channel with a sticky message is checked once (moved when it isn't the last message).
func (b *Bot) stickyStartup() {
	ctx, cancel := b.ctx()
	defer cancel()
	for _, r := range b.stickyRefs(ctx, "") {
		if r.msgID != "" {
			b.stickyMark(r.channel, time.Time{}) // due now (the stickyEvery limit still applies)
		}
		if r.dash {
			b.sweepDashboards(r.channel, r.msgID)
		}
	}
}

// stickyDue moves the sticky messages of every marked channel that is due.
func (b *Bot) stickyDue() {
	b.sticky.runMu.Lock()
	defer b.sticky.runMu.Unlock()
	b.sticky.mu.Lock()
	marked := map[string]time.Time{}
	for ch, at := range b.sticky.dirty {
		marked[ch] = at
	}
	b.sticky.mu.Unlock()
	if len(marked) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	now := b.now()
	for ch, at := range marked {
		if now.Sub(at) < stickyQuiet {
			continue
		}
		if last := b.stickyMovedAt(ctx, ch); !last.IsZero() && now.Sub(last) < stickyEvery {
			continue
		}
		b.sticky.mu.Lock()
		if b.sticky.dirty[ch] != at {
			b.sticky.mu.Unlock()
			continue // another post came meanwhile: wait again
		}
		delete(b.sticky.dirty, ch)
		b.sticky.mu.Unlock()
		b.stickyMove(ctx, ch, now)
	}
}

// stickyMovedAt: the time of ch's last move (meta), zero when none.
func (b *Bot) stickyMovedAt(ctx context.Context, ch string) time.Time {
	kv := b.uxKV()
	if kv == nil {
		return time.Time{}
	}
	v, _ := kv.Meta(ctx, metaStickyMoved+ch)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// stickyMove: ch's sticky messages are posted again at the bottom unless one of them is already the last message.
func (b *Bot) stickyMove(ctx context.Context, ch string, now time.Time) {
	var refs []stickyRef
	for _, r := range b.stickyRefs(ctx, ch) {
		if r.msgID != "" {
			refs = append(refs, r)
		}
	}
	if len(refs) == 0 {
		return
	}
	c, err := b.s.Channel(ch)
	if err != nil {
		log.Printf("sticky: channel %s: %v (checked again at the next post or start)", ch, err)
		if slices.ContainsFunc(refs, func(r stickyRef) bool { return r.dash }) {
			b.stickyMark(ch, now.Add(dashRetry))
		}
		return
	}
	b.sticky.mu.Lock()
	fresh := b.sticky.fresh[ch]
	delete(b.sticky.fresh, ch)
	b.sticky.mu.Unlock()
	if slices.ContainsFunc(refs, func(r stickyRef) bool { return c.LastMessageID == r.msgID }) { // already at the bottom
		if !fresh {
			return
		}
		refs = slices.DeleteFunc(refs, func(r stickyRef) bool { return !r.dash })
	}
	if kv := b.uxKV(); kv != nil {
		_ = kv.SetMeta(ctx, metaStickyMoved+ch, strconv.FormatInt(now.Unix(), 10))
	}
	for _, r := range refs {
		if r.dash {
			b.moveDashboard(ctx, r)
		} else if r.board {
			b.moveBoard(ctx, r)
		} else {
			b.movePanel(ctx, r)
		}
	}
}

// stickyDelete deletes an old copy; a failure (other than "already gone") is remembered and retried at the next move
// in that channel. Earlier failures are retried first.
func (b *Bot) stickyDelete(ctx context.Context, ch, old string) {
	kv := b.uxKV()
	var pending []string
	if kv != nil {
		if v, _ := kv.Meta(ctx, metaStickyOld+ch); v != "" {
			pending = strings.Split(v, ",")
		}
	}
	var keep []string
	for _, id := range append(pending, old) {
		if id == "" {
			continue
		}
		err := b.s.ChannelMessageDelete(ch, id)
		var re *discordgo.RESTError
		if err != nil && !(errors.As(err, &re) && re.Response != nil && re.Response.StatusCode == http.StatusNotFound) {
			log.Printf("sticky: deleting old copy %s in %s: %v (a duplicate stays until the next move)", id, ch, err)
			keep = append(keep, id)
		}
	}
	if kv != nil && (len(pending) > 0 || len(keep) > 0) {
		if len(keep) > 20 {
			keep = keep[len(keep)-20:]
		}
		_ = kv.SetMeta(ctx, metaStickyOld+ch, strings.Join(keep, ","))
	}
}

// movePanel: a fresh panel at the bottom, its id stored, then the old one deleted.
func (b *Bot) movePanel(ctx context.Context, r stickyRef) {
	kv := b.uxKV()
	b.ux.postMu.Lock()
	defer b.ux.postMu.Unlock()
	if cur, _ := kv.Meta(ctx, metaPanelMsg+r.guildID); cur != r.msgID {
		return // re-posted meanwhile (/setup or the deleted-panel check)
	}
	msg, err := b.s.ChannelMessageSendComplex(r.channel, silent(b.panelMessage(b.panelStatusLine())))
	if err != nil {
		log.Printf("sticky: panel post in %s: %v", r.guildID, err)
		return
	}
	if err := kv.SetMeta(ctx, metaPanelMsg+r.guildID, msg.ID); err != nil {
		log.Printf("sticky: panel id in %s: %v (keeping the old panel)", r.guildID, err)
		_ = b.s.ChannelMessageDelete(r.channel, msg.ID)
		return
	}
	b.stickyDelete(ctx, r.channel, r.msgID)
}

// moveBoard: a fresh board (the current list) at the bottom, its id stored (later edits go there), then the old one
// deleted. Never pings.
func (b *Bot) moveBoard(ctx context.Context, r stickyRef) {
	st := &b.b17
	st.refreshMu.Lock()
	defer st.refreshMu.Unlock()
	if cur, _ := b.store.Meta(ctx, "lfb_msg:"+r.guildID); cur != r.msgID {
		return
	}
	g := b.guild(r.guildID)
	if g == nil {
		return
	}
	es, online, err := b.lfbState(ctx)
	if err != nil {
		log.Printf("sticky: lfb entries: %v", err)
		return
	}
	text, comps, key := b.lfbView(ctx, g, es, online) // batch 60: find60.go
	msg, err := b.s.ChannelMessageSendComplex(r.channel, silent(&discordgo.MessageSend{Content: text, Components: comps,
		AllowedMentions: noMentions()}))
	if err != nil {
		log.Printf("sticky: lfb board post in %s: %v", r.guildID, err)
		return
	}
	if err := b.store.SetMeta(ctx, "lfb_msg:"+r.guildID, msg.ID); err != nil {
		log.Printf("sticky: lfb board id in %s: %v (keeping the old board)", r.guildID, err)
		_ = b.s.ChannelMessageDelete(r.channel, msg.ID)
		return
	}
	st.mu.Lock()
	if st.shown == nil {
		st.shown = map[string]string{}
	}
	st.shown[r.guildID] = key
	st.mu.Unlock()
	b.stickyDelete(ctx, r.channel, r.msgID)
}

// moveDashboard: a fresh dashboard (the current state) at the bottom of #mod, its id stored (later edits go there),
// then the old one deleted (batch 29). Never pings.
func (b *Bot) moveDashboard(ctx context.Context, r stickyRef) {
	b.dash.run.Lock()
	defer b.dash.run.Unlock()
	if cur, _ := b.store.Meta(ctx, "dashboard_msg:"+r.guildID); cur != r.msgID {
		return
	}
	g := b.guild(r.guildID)
	if g == nil {
		return
	}
	d := b.dashData(ctx, g)
	text, comps := DashboardText(d), DashboardComponents(d)
	// Batch 52 (bot audit UX-8): no "Updated …" line (batch 43 dropped it from the dashboard).
	msg, err := b.s.ChannelMessageSendComplex(r.channel, silent(&discordgo.MessageSend{Content: text, Components: comps, AllowedMentions: noMentions()}))
	if err != nil {
		log.Printf("sticky: dashboard post in %s: %v", r.guildID, err)
		b.forgetGoneChannel(ctx, "dashboard_channel:"+r.guildID, err)
		b.stickyFresh(r.channel, b.now().Add(dashRetry))
		return
	}
	if err := b.store.SetMeta(ctx, "dashboard_msg:"+r.guildID, msg.ID); err != nil {
		log.Printf("sticky: dashboard id in %s: %v (keeping the old one)", r.guildID, err)
		_ = b.s.ChannelMessageDelete(r.channel, msg.ID)
		b.stickyFresh(r.channel, b.now().Add(dashRetry))
		return
	}
	b.dashNews(ctx, r.guildID, r.channel, d, true)
	b.dash.mu.Lock()
	if b.dash.hash != nil {
		delete(b.dash.hash, r.guildID) // the next refresh compares against the new message
	}
	b.dash.mu.Unlock()
	b.stickyDelete(ctx, r.channel, r.msgID)
	b.sweepDashboards(r.channel, msg.ID)
}
