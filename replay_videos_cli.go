package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"wwfc/api"
	"wwfc/replayvideo"
)

const replayVideosUsage = `usage: wwfc replay-videos list [-all]           videos that are waiting or being made (-all: every job); nothing = no output
       wwfc replay-videos take [-again] <job>    start one: prints what the machine that makes it needs, with a new upload code
       wwfc replay-videos give-up <job> <why>    end one that can't be made`

// replayVideosMain is the operator's side of the replay videos (batch 178), run in the server's directory as its user. list only reads
// the queue's file. The others ask the running server, which is the only one that changes the queue.
func replayVideosMain(args []string, base, secret string, out io.Writer) int {
	usage := func() int { fmt.Fprintln(out, replayVideosUsage); return 2 }
	if len(args) == 0 {
		return usage()
	}
	q := map[string]any{"secret": secret, "op": args[0]}
	switch rest := args[1:]; args[0] {
	case "list":
		if len(rest) > 1 || len(rest) == 1 && rest[0] != "-all" {
			return usage()
		}
		if err := replayvideo.List(replayvideo.Videos.Dir, len(rest) == 1, time.Now(), out); err != nil {
			fmt.Fprintln(out, "replay-videos:", err)
			return 1
		}
		return 0
	case "take":
		if i := slices.Index(rest, "-again"); i >= 0 {
			q["again"], rest = true, slices.Delete(slices.Clone(rest), i, i+1)
		}
		if len(rest) != 1 {
			return usage()
		}
		q["job"] = rest[0]
	case "give-up":
		if len(rest) < 2 {
			return usage()
		}
		q["job"], q["why"] = rest[0], strings.Join(rest[1:], " ")
	default:
		return usage()
	}
	body, _ := json.Marshal(q)
	c := http.Client{Timeout: 10 * time.Second}
	res, err := c.Post(base+"/api/ffc/admin/videos", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(out, "replay-videos: the server does not answer:", err)
		return 1
	}
	defer res.Body.Close()
	var a struct {
		Error string         `json:"error"`
		Taken api.VideoTaken `json:"taken"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&a); err != nil || res.StatusCode != http.StatusOK {
		fmt.Fprintf(out, "replay-videos: refused (%d %q)\n", res.StatusCode, a.Error)
		return 1
	}
	if args[0] == "take" {
		t := a.Taken
		fmt.Fprintf(out, "job=%s\ncode=%s\nrecord=%s\nbattle=%d\nversions=%s\nuntil=%s\n", t.Job, t.Code, t.Record, t.Battle, strings.Join(t.Versions, ","), t.Until.UTC().Format(time.RFC3339))
	}
	return 0
}
