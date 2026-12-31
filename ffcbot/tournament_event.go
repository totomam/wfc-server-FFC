package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Discord scheduled event per tournament (batch 17c, owner-approved). /tournament-admin create also creates a server
// event (external, location "FFC online / Discord", start = the tournament's start: the new `starts_at` option, else
// the sign-up deadline), so members can press Interested and Discord sends its own reminders (the bot never DMs).
// It follows the tournament: the description shows the stage, the event goes live when the tournament starts and
// ends when it finishes; a cancelled tournament cancels it (or ends it, once live). No start time, or a start less
// than a minute away: no event (the reply says so). The bot needs Manage Events (Create Events); without it the
// event is skipped and the mod log gets one line per tournament. An event deleted by hand is not made again.
// Config `tournament_events` (default on).

// EventLocation: where the event is (external events need a location).
const EventLocation = "FFC online / Discord"

// eventLength: the event's planned end after its start. Discord ends an external event by itself then, for good, so it is
// longer than a tournament takes; the end of the tournament ends the event earlier.
func eventLength(t *Tournament) time.Duration {
	return max(7*24*time.Hour, 10*time.Duration(t.RoundHours)*time.Hour)
}

// TEvent is a tournament_events row.
type TEvent struct {
	TID      int64
	StartsAt time.Time // zero = none given
	EventID  string    // "" = none (not made, refused, or deleted by hand: Gone)
	Hash     string    // what the event shows now
	Status   int       // the event's status as last set (discordgo.GuildScheduledEventStatus)
	Gone     bool      // deleted by hand or refused for good: don't make it again
}

// EventStart: when tournament t starts for the event (zero = unknown).
func EventStart(t *Tournament, e TEvent) time.Time {
	if _, start, _ := confOf(t, e.StartsAt).schedule(); !start.IsZero() {
		return start
	}
	return t.SignupDeadline
}

// EventStatusFor: the status the event should have for the tournament state, given the current one (Discord allows
// scheduled -> active -> completed and scheduled -> canceled only).
func EventStatusFor(state string, cur discordgo.GuildScheduledEventStatus) discordgo.GuildScheduledEventStatus {
	switch state {
	case TStateRunning:
		return discordgo.GuildScheduledEventStatusActive
	case TStateFinished:
		return discordgo.GuildScheduledEventStatusCompleted
	case TStateCancelled:
		if cur == discordgo.GuildScheduledEventStatusActive {
			return discordgo.GuildScheduledEventStatusCompleted
		}
		return discordgo.GuildScheduledEventStatusCanceled
	}
	return discordgo.GuildScheduledEventStatusScheduled
}

// EventDescription: the event's text (plain: event descriptions show markdown poorly).
func EventDescription(t *Tournament, ms []*TMatch, channel string) string {
	lines := []string{fmt.Sprintf("FFC tournament · %s · %s · tournament matches don't change ratings.", FormatLabel(t.Format), bestOfText(t.Format, t.BestOf, t.Rules))}
	if t.TierLimit != "" { // batch 177
		lines = append(lines, "T"+tierLimitText(t.TierLimit)[1:]+" (a vivosaur's tier: /vivo).")
	}
	if t.State == TStateSignup && !t.SignupsOver && !t.SignupsFull {
		where := "the tournament channel"
		if channel != "" {
			where = "<#" + channel + ">"
		}
		lines = append(lines, "Sign up: the Sign up button in "+where+", or /tournament join. Link your game first (/link).")
	}
	lines = append(lines, "Stage: "+strings.ReplaceAll(ProgressLine(t, ms), "**", ""))
	return truncRunes(strings.Join(lines, "\n"), 1000)
}

func eventHash(parts ...string) string {
	h := sha1.Sum([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:8])
}

// permanentRefusal: Discord refused for good (403 or 400, or a missing-permissions code), not a passing failure.
// Batch 52 (bot audit T10).
func permanentRefusal(err error) bool {
	var re *discordgo.RESTError
	if !errors.As(err, &re) {
		return false
	}
	if re.Message != nil && re.Message.Code == discordgo.ErrCodeMissingPermissions {
		return true
	}
	return re.Response != nil && (re.Response.StatusCode == http.StatusForbidden || re.Response.StatusCode == http.StatusBadRequest)
}

// finishedEvent: Discord refused the edit because the event is over (its planned end passed).
func finishedEvent(err error) bool {
	var re *discordgo.RESTError
	return errors.As(err, &re) && re.Message != nil && re.Message.Code == discordgo.ErrCodeCannotUpdateAFinishedEvent
}

func isNotFound(err error) bool {
	var re *discordgo.RESTError
	return errors.As(err, &re) && re.Response != nil && re.Response.StatusCode == http.StatusNotFound
}

// syncTournamentEvent creates, edits or closes tournament t's event so it matches the tournament.
func (b *Bot) syncTournamentEvent(ctx context.Context, t *Tournament) {
	if !b.cfg().EventsOn() {
		return
	}
	e, err := b.store.TournamentEvent(ctx, t.ID)
	if err != nil || e.Gone {
		return
	}
	ms, _ := b.store.TMatches(ctx, t.ID)
	name := truncRunes(t.Name, 100)
	desc := EventDescription(t, ms, b.tChannel(t))
	start := EventStart(t, e)
	if e.EventID == "" {
		// Only a tournament that is still ahead gets an event.
		if t.State != TStateSignup && t.State != TStateCheckIn || start.IsZero() || !start.After(b.now().Add(time.Minute)) {
			return
		}
		end := start.Add(eventLength(t))
		ev, err := b.s.GuildScheduledEventCreate(t.GuildID, &discordgo.GuildScheduledEventParams{Name: name, Description: desc,
			ScheduledStartTime: &start, ScheduledEndTime: &end, PrivacyLevel: discordgo.GuildScheduledEventPrivacyLevelGuildOnly,
			EntityType: discordgo.GuildScheduledEventEntityTypeExternal, EntityMetadata: &discordgo.GuildScheduledEventEntityMetadata{Location: EventLocation}})
		if err != nil {
			// Batch 52 (bot audit T10): only a refusal (403, missing permissions, a 400) is for good; anything else
			// (5xx, timeout) is tried again at the next render (was: no event for this tournament ever).
			if !permanentRefusal(err) {
				log.Printf("tournament %d event: %v (tried again later)", t.ID, err)
				return
			}
			e.Gone = true
			_ = b.store.SaveTournamentEvent(ctx, e)
			b.modLogOnce(ctx, t.GuildID, fmt.Sprintf("%d:event", t.ID), fmt.Sprintf("**%s**: no Discord event was made (%s). Give the bot **Manage Events** (Create Events) to get one for the next tournament.",
				escapeName(t.Name), discordReason(err)))
			return
		}
		e.EventID, e.Status, e.Hash = ev.ID, int(discordgo.GuildScheduledEventStatusScheduled), eventHash(name, desc, start.String())
		_ = b.store.SaveTournamentEvent(ctx, e)
		return
	}
	cur := discordgo.GuildScheduledEventStatus(e.Status)
	if cur == discordgo.GuildScheduledEventStatusCompleted || cur == discordgo.GuildScheduledEventStatusCanceled {
		return
	}
	if cur == discordgo.GuildScheduledEventStatusScheduled && !start.IsZero() && !start.After(b.now()) {
		cur = discordgo.GuildScheduledEventStatusActive // Discord starts an external event by itself at its time
	}
	want := EventStatusFor(t.State, cur)
	if cur == discordgo.GuildScheduledEventStatusActive && want == discordgo.GuildScheduledEventStatusScheduled {
		want = cur // it can't go back
	}
	hash := eventHash(name, desc, start.String())
	if want == cur && hash == e.Hash {
		return
	}
	// Finishing straight from scheduled (the start edit failed earlier): go live first.
	if cur == discordgo.GuildScheduledEventStatusScheduled && want == discordgo.GuildScheduledEventStatusCompleted {
		if _, err := b.s.GuildScheduledEventEdit(t.GuildID, e.EventID, &discordgo.GuildScheduledEventParams{Status: discordgo.GuildScheduledEventStatusActive}); err == nil {
			cur = discordgo.GuildScheduledEventStatusActive
		}
	}
	p := &discordgo.GuildScheduledEventParams{Name: name, Description: desc}
	if want == discordgo.GuildScheduledEventStatusScheduled && start.After(b.now().Add(time.Minute)) {
		// Batch 59 (M40): a start moved by Edit before the tournament starts moves the event too.
		end := start.Add(eventLength(t))
		p.ScheduledStartTime, p.ScheduledEndTime = &start, &end
	}
	if want != cur {
		p.Status = want
	}
	_, err = b.s.GuildScheduledEventEdit(t.GuildID, e.EventID, p)
	switch {
	case isNotFound(err):
		e.EventID, e.Gone = "", true // deleted by hand: leave it
	case finishedEvent(err):
		e.Status = int(discordgo.GuildScheduledEventStatusCompleted)
	case err != nil:
		log.Printf("tournament %d event: %v", t.ID, err) // tried again at the next change
		return
	default:
		e.Status, e.Hash = int(want), hash
	}
	_ = b.store.SaveTournamentEvent(ctx, e)
}

// EventLine: the /tournament-admin create reply's line about the event.
func (b *Bot) eventLine(ctx context.Context, t *Tournament) string {
	if !b.cfg().EventsOn() {
		return ""
	}
	e, err := b.store.TournamentEvent(ctx, t.ID)
	switch {
	case err != nil:
		return ""
	case e.EventID != "":
		return fmt.Sprintf("\nDiscord event made for %s: members can select **Interested** for Discord's reminders.", WhenConfirm(EventStart(t, e)))
	case e.Gone:
		return "\nNo Discord event: Discord refused it. Check that the bot has **Create Events** here."
	case EventStart(t, e).IsZero():
		return "\n-# Want a Discord event? Set a start time with **Edit**."
	}
	return "\nNo Discord event: the start is too close."
}
