package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wwfc/replayvideo"
)

func TestReplayVideosCommand(t *testing.T) {
	saved := replayvideo.Videos.Dir
	replayvideo.Videos.Dir = t.TempDir()
	defer func() { replayvideo.Videos.Dir = saved }()
	var got map[string]any
	answer, status := `{"success":true,"taken":{"job":"k1","code":"c1","record":"r.jsonl.gz","battle":2,"versions":["nogaps","gaps"],"until":"2026-12-28T15:00:00Z"}}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		if r.URL.Path != "/api/ffc/admin/videos" || json.NewDecoder(r.Body).Decode(&got) != nil {
			t.Error(r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	run := func(args ...string) (int, string) {
		var b bytes.Buffer
		return replayVideosMain(args, srv.URL, "s", &b), b.String()
	}
	if code, ok := cliMain([]string{"replay-videos", "list"}, os.Stdin, new(bytes.Buffer)); !ok || code != 0 {
		t.Error("list needs the settings", code, ok)
	}
	if code, out := run("list"); code != 0 || out != "" {
		t.Errorf("nothing waiting: %d %q", code, out)
	}
	if err := os.WriteFile(filepath.Join(replayvideo.Videos.Dir, "queue.json"), []byte(`[{"key":"k1","state":"waiting","record":"r","battle":1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := run("list"); code != 0 || !strings.HasPrefix(out, "k1 waiting r battle=1 ") {
		t.Errorf("%d %q", code, out)
	}
	if code, out := run("take", "-again", "k1"); code != 0 || out != "job=k1\ncode=c1\nrecord=r.jsonl.gz\nbattle=2\nversions=nogaps,gaps\nuntil=2026-12-28T15:00:00Z\n" ||
		got["job"] != "k1" || got["again"] != true || got["secret"] != "s" {
		t.Errorf("%d %q %v", code, out, got)
	}
	if code, _ := run("give-up", "k1", "no", "luck"); code != 0 || got["why"] != "no luck" || got["op"] != "give-up" {
		t.Error(code, got)
	}
	for _, bad := range [][]string{{}, {"x"}, {"take"}, {"take", "a", "b"}, {"give-up", "a"}, {"list", "x"}} {
		if code, out := run(bad...); code != 2 || !strings.HasPrefix(out, "usage") {
			t.Error(bad, code, out)
		}
	}
	answer, status = `{"error":"no_such_job"}`, 404
	if code, out := run("take", "k1"); code != 1 || !strings.Contains(out, "no_such_job") {
		t.Error(code, out)
	}
	srv.Close()
	if code, _ := run("take", "k1"); code != 1 {
		t.Error("no server", code)
	}
}
