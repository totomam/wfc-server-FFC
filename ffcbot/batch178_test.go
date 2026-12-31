package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func video178(state string) Video {
	at := t0.Add(72 * time.Hour)
	return Video{Record: "r.jsonl.gz", Battle: 2, Started: t0, Name: "Me", Other: "R_ex*", State: state, ID: "abc", Expires: &at}
}

func TestB178Text(t *testing.T) {
	const restore = "http://host/ffc/restore_fc"
	l := VideoList{Videos: []Video{video178(""), video178("waiting"), video178("ready"), video178("failed"), video178("expired")}, Left: 2, LeftAll: 3, Hours: 72}
	text, pick := VideoText(l, restore)
	for _, want := range []string{`vs R\_ex\*`, "being made. <http://host/ffc/video/abc>", "**ready** until <t:", "couldn't be made", "within a few hours", "3 days", "Anyone with the link"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in %q", want, text)
		}
	}
	if len(pick) != 3 || pick[0].Value != "r.jsonl.gz|2" || pick[0].Label != "vs R_ex*" || !strings.Contains(pick[0].Description, "battle 2") || strings.Contains(text, "Japanese") {
		t.Errorf("%+v", pick)
	}
	l.Left = 0
	if text, pick := VideoText(l, restore); pick != nil || !strings.Contains(text, "as many videos") {
		t.Error(text)
	}
	l.Left, l.LeftAll, l.OpensAt = 1, 0, t0
	if text, pick := VideoText(l, restore); pick != nil || !strings.Contains(text, "All of today's videos are taken. New ones from <t:") {
		t.Error(text)
	}
	if text, _ := VideoText(VideoList{}, restore); !strings.Contains(text, "No online battles yet") {
		t.Error(text)
	}
	if text, _ := VideoText(VideoList{JPSkipped: true}, restore); strings.Contains(text, "No online battles") || !strings.Contains(text, "Japanese game can't") {
		t.Error(text)
	}
	many := VideoList{Left: 1, LeftAll: 1, Hours: 30}
	for range 10 {
		v := video178("ready")
		v.Other = strings.Repeat("*", 16)
		many.Videos = append(many.Videos, v)
	}
	if text, _ := VideoText(many, restore); len([]rune(text)) > 2000 {
		t.Error("too long for Discord:", len([]rune(text)))
	}
	if keepText(30) != "30 hours" || keepText(24) != "24 hours" || keepText(48) != "2 days" {
		t.Error("keepText")
	}
}

// The command is in the list only when the config says so.
func TestB178Command(t *testing.T) {
	n := len(commands)
	if got := commandsFor(&Config{}, commands); len(got) != n {
		t.Error("in the list while off")
	}
	on := commandsFor(&Config{Batch178: Batch178{ReplayVideos: true}}, commands)
	if len(on) != n+1 || on[n].Name != "video" || on[n].DefaultMemberPermissions != nil || len(commands) != n {
		t.Error("not in the list while on")
	}
}

func TestB178Flow(t *testing.T) {
	var asked map[string]any
	refuse := ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/ffc/bot/videos" && r.URL.Query().Get("discord_id") == b31Owner:
			_ = json.NewEncoder(w).Encode(map[string]any{"videos": []Video{video178("")}, "left": 2, "left_all": 3, "hours": 72, "opens_at": t0})
		case r.URL.Path == "/api/ffc/bot/video" && r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &asked)
			if refuse != "" {
				w.WriteHeader(429)
				_, _ = w.Write([]byte(`{"error":"` + refuse + `"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"video": video178("waiting")})
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"not_linked"}`))
		}
	}))
	defer api.Close()
	b, fd, _ := restoreTestBot(t)
	b.api = NewServerAPI(api.URL, "k")
	send := func(user, rest string) []discordCall {
		var i discordgo.InteractionCreate
		if err := json.Unmarshal([]byte(`{"id":"i","application_id":"app","token":"tok","guild_id":"`+testMain+`","channel_id":"public",
			"member":{"user":{"id":"`+user+`","username":"x"},"roles":[],"permissions":"0"},`+rest+`}`), &i); err != nil {
			t.Fatal(err)
		}
		fd.take()
		b.onInteraction(b.s, &i)
		return fd.take()
	}
	const slash = `"type":2,"data":{"id":"c","name":"video","type":1}`
	calls := send(b31Owner, slash)
	if text := sentText(calls); !strings.Contains(text, "vid:pick") || !strings.Contains(text, "r.jsonl.gz|2") || !strings.Contains(calls[0].Body, `"flags":64`) {
		t.Error(text)
	}
	if text := sentText(send("100000000000000777", slash)); !strings.Contains(text, "ux:p:link") {
		t.Error(text)
	}
	const pick = `"type":3,"message":{"id":"m","flags":64},"data":{"custom_id":"vid:pick","component_type":3,"values":["r.jsonl.gz|2"]}`
	text := sentText(send(b31Owner, pick))
	if !strings.Contains(text, "/ffc/video/abc") || !strings.Contains(text, "a few hours") || asked["record"] != "r.jsonl.gz" || asked["battle"] != 2.0 || asked["discord_id"] != b31Owner {
		t.Error(text, asked)
	}
	refuse = "day_full"
	if text := sentText(send(b31Owner, pick)); !strings.Contains(text, "All of today's videos are taken. New ones from") {
		t.Error(text)
	}
	for _, code := range []string{"videos_off", "daily_limit", "queue_full", "no_such_battle", "x"} {
		if VideoErrorText(&APIError{429, code}, t0) == "" {
			t.Error(code)
		}
	}
}
