package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 178: /video. A player picks one of their last recorded battles and gets a link; the video appears there when it is made (the game
// server's page, wwfc FFC.md "Replay videos"). Every answer is private, and the link works at once: the page says how far the video is,
// so nothing has to be sent later. The game server checks whose battle it is and keeps the queue and the limits; the bot stores nothing.
//
// "replay_videos" in ffcbot.json (default false) puts the command in Discord's list; like every change of the list it needs a restart.
// The game server has a switch of its own (ffc_match.json).

type Batch178 struct {
	ReplayVideos bool `json:"replay_videos,omitempty"`
}

const videoPrefix = "vid:"

var videoCommand = &discordgo.ApplicationCommand{Name: "video", Description: "Get a video of one of your last online battles"}

// commandsFor: the command list for the config.
func commandsFor(cfg *Config, list []*discordgo.ApplicationCommand) []*discordgo.ApplicationCommand {
	if !cfg.ReplayVideos {
		return list
	}
	return append(list[:len(list):len(list)], videoCommand)
}

// Video is one battle in the game server's answer.
type Video struct {
	Record  string     `json:"record"`
	Battle  int        `json:"battle"`
	Started time.Time  `json:"started_at"`
	Name    string     `json:"name"`
	Other   string     `json:"opponent"`
	Bot     bool       `json:"bot"`
	State   string     `json:"state"` // "" | waiting | rendering | ready | failed | expired
	ID      string     `json:"id"`
	Ahead   int        `json:"ahead"`
	Expires *time.Time `json:"expires_at"`
}

type VideoList struct {
	Videos    []Video   `json:"videos"`
	Left      int       `json:"left"`     // how many this player may still ask for
	LeftAll   int       `json:"left_all"` // and everybody together today
	OpensAt   time.Time `json:"opens_at"`
	JPSkipped bool      `json:"jp_skipped"`
	Hours     int       `json:"hours"`
}

func (a *ServerAPI) Videos(ctx context.Context, discordID string) (VideoList, error) {
	var out VideoList
	err := a.do(ctx, "GET", "/api/ffc/bot/videos?discord_id="+url.QueryEscape(discordID), nil, &out)
	return out, err
}

func (a *ServerAPI) AskVideo(ctx context.Context, discordID, record string, battle int) (Video, error) {
	var out struct {
		Video Video `json:"video"`
	}
	err := a.do(ctx, "POST", "/api/ffc/bot/video", map[string]any{"discord_id": discordID, "record": record, "battle": battle}, &out)
	return out.Video, err
}

// videoURL is a video's page, on the same site as the restore page.
func videoURL(restore, id string) string {
	return strings.TrimSuffix(restore, "/restore_fc") + "/video/" + id
}

// keepText: "3 days", "30 hours".
func keepText(hours int) string {
	if hours >= 48 && hours%24 == 0 {
		return strconv.Itoa(hours/24) + " days"
	}
	return strconv.Itoa(hours) + " hours"
}

// VideoErrorText is the private answer to a refusal of the game server.
func VideoErrorText(err error, opens time.Time) string {
	var e *APIError
	if errors.As(err, &e) {
		switch e.Code {
		case "videos_off":
			return "Replay videos are switched off at the moment."
		case "not_linked":
			return LinkFirstText("use `/video` again") // with linkFirstButtons
		case "daily_limit":
			return "You've asked for as many videos as you can for now. Try again tomorrow."
		case "day_full":
			return dayFullText(opens)
		case "queue_full":
			return "Too many videos are waiting right now. Try again later."
		case "no_such_battle":
			return "That battle isn't in your list any more. Use `/video` again."
		}
	}
	return "The game server didn't answer. Try again in a minute."
}

func videoErrorButtons(err error) []discordgo.MessageComponent {
	if e := (*APIError)(nil); errors.As(err, &e) && e.Code == "not_linked" {
		return linkFirstButtons()
	}
	return nil
}

func dayFullText(opens time.Time) string {
	if opens.IsZero() {
		return "All of today's videos are taken. Try again tomorrow."
	}
	return fmt.Sprintf("All of today's videos are taken. New ones from <t:%d:t> (<t:%d:R>).", opens.Unix(), opens.Unix())
}

// videoState: one line for a battle that has a video.
func videoState(v Video, restore string) string {
	at := fmt.Sprintf("vs %s, <t:%d:f>: ", escapeName(videoOpponent(v)), v.Started.Unix())
	link := "<" + videoURL(restore, v.ID) + ">"
	switch v.State {
	case "waiting", "rendering":
		return at + "being made. " + link
	case "ready":
		if v.Expires != nil {
			return at + fmt.Sprintf("**ready** until <t:%d:f>. ", v.Expires.Unix()) + link
		}
		return at + "**ready**. " + link
	case "failed":
		return at + "couldn't be made. You can ask again."
	}
	return ""
}

func videoOpponent(v Video) string {
	if v.Other == "" {
		return "?"
	}
	return v.Other
}

// VideoText is the answer to /video; pick = with a select of the battles that have no video.
func VideoText(l VideoList, restore string) (text string, pick []discordgo.SelectMenuOption) {
	var sb strings.Builder
	sb.WriteString("**Replay videos**\n")
	for _, v := range l.Videos {
		if s := videoState(v, restore); s != "" {
			sb.WriteString("• " + s + "\n")
		}
		if v.State != "" && v.State != "failed" && v.State != "expired" {
			continue
		}
		pick = append(pick, discordgo.SelectMenuOption{Label: truncRunes("vs "+videoOpponent(v), 100), Value: v.Record + "|" + strconv.Itoa(v.Battle),
			Description: v.Started.UTC().Format("Jan 2, 15:04") + " UTC, battle " + strconv.Itoa(v.Battle) + " of that match"})
	}
	switch {
	case len(l.Videos) == 0 && !l.JPSkipped:
		sb.WriteString("No online battles yet. Play one, then use `/video` again.\n")
	case len(pick) == 0:
	case l.Left <= 0:
		sb.WriteString("You've asked for as many videos as you can for now. Try again tomorrow.\n")
		pick = nil
	case l.LeftAll <= 0:
		sb.WriteString(dayFullText(l.OpensAt) + "\n")
		pick = nil
	default:
		sb.WriteString("Pick a battle. The video is usually ready within a few hours and stays online for " + keepText(l.Hours) + ". Anyone with the link can watch it.\n")
	}
	if l.JPSkipped {
		sb.WriteString("Battles with the Japanese game can't be made into a video yet.\n")
	}
	return truncRunes(sb.String(), 1990), pick
}

func (b *Bot) cmdVideo(i *discordgo.InteractionCreate) {
	b.defer_(i, true)
	ctx, cancel := b.ctx()
	defer cancel()
	l, err := b.api.Videos(ctx, i.Member.User.ID)
	if err != nil {
		b.logVideo(err)
		b.editReplyComps(i, VideoErrorText(err, time.Time{}), videoErrorButtons(err))
		return
	}
	text, pick := VideoText(l, b.cfg().Restore())
	if len(pick) == 0 {
		b.editReply(i, text)
		return
	}
	b.editReplyComps(i, text, []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.SelectMenu{MenuType: discordgo.StringSelectMenu, CustomID: videoPrefix + "pick", Placeholder: "Which battle?", Options: pick}}}})
}

// onVideoPick: a battle was picked in the player's own private answer.
func (b *Bot) onVideoPick(i *discordgo.InteractionCreate) {
	vals := i.MessageComponentData().Values
	if len(vals) != 1 {
		return
	}
	record, n, _ := strings.Cut(vals[0], "|")
	battle, err := strconv.Atoi(n)
	if err != nil {
		return
	}
	b.deferPrivate(i)
	ctx, cancel := b.ctx()
	defer cancel()
	v, err := b.api.AskVideo(ctx, i.Member.User.ID, record, battle)
	if err != nil {
		b.logVideo(err)
		var opens time.Time
		if l, lerr := b.api.Videos(ctx, i.Member.User.ID); lerr == nil {
			opens = l.OpensAt
		}
		b.editReplyComps(i, VideoErrorText(err, opens), videoErrorButtons(err))
		return
	}
	link := videoURL(b.cfg().Restore(), v.ID)
	text := "Your video vs " + escapeName(videoOpponent(v)) + " is on the list. It will be here, usually within a few hours:\n<" + link + ">\nKeep the link, or use `/video` to see it again."
	if v.State == "ready" {
		text = "This video is already there:\n<" + link + ">"
	}
	b.editReplyComps(i, text, nil)
}

func (b *Bot) logVideo(err error) {
	var e *APIError
	if !errors.As(err, &e) || e.Status >= 500 {
		log.Printf("replay video: %v", err)
	}
}
