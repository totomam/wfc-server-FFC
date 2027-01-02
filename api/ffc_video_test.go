package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/replayvideo"
)

const (
	videoSecret = "the admin secret of the test"
	videoRec    = "20261227-120000_1900000001_1900000002.jsonl.gz"
)

type videoDB struct{ database.Connection }

func (videoDB) DiscordProfiles(id string) ([]database.DiscordProfile, error) {
	switch id {
	case "100000000000000001":
		return []database.DiscordProfile{{ProfileID: 1900000001, DiscordID: id}}, nil
	case "100000000000000002":
		return []database.DiscordProfile{{ProfileID: 1900000002, DiscordID: id}}, nil
	}
	return nil, nil
}

func videoFrame(id uint32, rest ...byte) string {
	b := binary.LittleEndian.AppendUint32([]byte{1, 0, 0, 0}, id)
	b = append(b, rest...)
	binary.LittleEndian.PutUint16(b[2:], uint16(len(b)))
	return hex.EncodeToString(b)
}

// videoCfgMu guards the settings while a download reads them.
var videoCfgMu sync.Mutex

func videoRate(cfg *replayvideo.Settings, n int64) {
	videoCfgMu.Lock()
	defer videoCfgMu.Unlock()
	cfg.BytesPerSec = n
}

// videoServer is the server with the feature on and one record of two battles.
func videoServer(t *testing.T) (*httptest.Server, *replayvideo.Settings) {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, videoRec))
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	fmt.Fprintln(z, `{"summary":{"start":"2026-12-27T12:00:00Z","duration_s":60,"legs":[{"pid":1900000001,"region":"US"},{"pid":1900000002,"region":"US"}]}}`)
	line := func(at, leg int, h string) {
		fmt.Fprintf(z, "{\"t\":%d,\"from\":%d,\"kind\":1,\"hex\":\"%s\"}\n", at, leg, h)
	}
	line(1, 0, videoFrame(0x100b4, 0, 0, 0, 0, '<', 0, 'b', 0, '>', 0, 0, 0))
	line(2, 1, videoFrame(0x100b4, 1, 0, 0, 0, 'R', 0, 'e', 0, 'x', 0, 0, 0))
	for _, at := range []int{1000, 60000} {
		line(at, 0, videoFrame(0x100ba, 0, 0, 0, 0))
		line(at+1, 1, videoFrame(0x100ba, 1, 0, 0, 0))
		line(at+2, 0, videoFrame(0x100d7, 0, 0, 0, 0))
		line(at+3, 0, videoFrame(0x100e5, 0, 0, 0, 0))
	}
	if z.Close() != nil || f.Close() != nil {
		t.Fatal("record")
	}
	cfg := &replayvideo.Settings{On: true, Keep: 72 * time.Hour, MaxBytes: 100 << 20, FileBytes: 20 << 20, PerDay: 9, PerPlayer: 2,
		MaxWaiting: 9, Lease: time.Hour, Downloads: 3, DownsEach: 2, BytesPerSec: 1 << 30}
	saved, savedRec, savedKey, savedDB, savedSecret := videoStore, videoRecords, botAPIKey, botDB, apiSecret
	apiSecret = videoSecret
	videoStore = &replayvideo.Store{Dir: filepath.Join(dir, "videos"), Settings: func() replayvideo.Settings { videoCfgMu.Lock(); defer videoCfgMu.Unlock(); return *cfg }, Now: time.Now,
		Free: func(string) (int64, error) { return 100 << 30, nil }}
	videoRecords = func() string { return dir }
	botAPIKey, botDB = testBotKey, &videoDB{}
	ffclimit.Disabled.Store(true)
	mux := http.NewServeMux()
	RegisterHandlers(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		videoStore, videoRecords, botAPIKey, botDB, apiSecret = saved, savedRec, savedKey, savedDB, savedSecret
		ffclimit.Disabled.Store(false)
	})
	return srv, cfg
}

func videoDo(t *testing.T, r *http.Request) (*http.Response, []byte) {
	t.Helper()
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, b
}

func videoGet(t *testing.T, url string, h ...string) (*http.Response, []byte) {
	r, _ := http.NewRequest("GET", url, nil)
	for i := 0; i+1 < len(h); i += 2 {
		r.Header.Set(h[i], h[i+1])
	}
	return videoDo(t, r)
}

func videoBot(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	r, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	r.Header.Set(BotKeyHeader, testBotKey)
	res, b := videoDo(t, r)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out
}

func hashOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

var videoNonce = 0

func videoSigned(srv *httptest.Server, code, method, target string, body []byte) *http.Request {
	r, _ := http.NewRequest(method, srv.URL+target, bytes.NewReader(body))
	videoNonce++
	at, nonce := strconv.FormatInt(time.Now().Unix(), 10), fmt.Sprintf("%032x", videoNonce)
	r.Header.Set(replayvideo.HeaderTime, at)
	r.Header.Set(replayvideo.HeaderNonce, nonce)
	r.Header.Set(replayvideo.HeaderBody, hashOf(body))
	r.Header.Set(replayvideo.HeaderSignature, replayvideo.SignRequest(code, method, target, at, nonce, hashOf(body)))
	return r
}

// videoSend sends a signed request for the job and checks the signature of the answer.
func videoSend(t *testing.T, srv *httptest.Server, j VideoTaken, method, op string, body []byte) (int, map[string]any) {
	t.Helper()
	r := videoSigned(srv, j.Code, method, VideoUploadPath+j.Job+op, body)
	res, b := videoDo(t, r)
	if want := replayvideo.SignReply(j.Code, r.Header.Get(replayvideo.HeaderNonce), res.StatusCode, hashOf(b)); res.Header.Get(replayvideo.HeaderSignature) != want {
		t.Errorf("%s: the answer %d is not signed", op, res.StatusCode)
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return res.StatusCode, out
}

func videoPiece(version string, at int, whole []byte) string {
	return fmt.Sprintf("/%s?at=%d&size=%d&sha256=%s", version, at, len(whole), hashOf(whole))
}

func videoAsk(t *testing.T, srv *httptest.Server, battle int) string {
	t.Helper()
	code, out := videoBot(t, srv, "POST", "/api/ffc/bot/video", fmt.Sprintf(`{"discord_id":"100000000000000001","record":%q,"battle":%d}`, videoRec, battle))
	if code != 200 {
		t.Fatal(code, out)
	}
	return out["video"].(map[string]any)["id"].(string)
}

// videoTake starts the job of a battle like the operator's command.
func videoTake(t *testing.T, srv *httptest.Server, battle int) VideoTaken {
	t.Helper()
	j, _, _ := videoStore.Of(videoRec, battle)
	r, _ := http.NewRequest("POST", srv.URL+"/api/ffc/admin/videos", strings.NewReader(fmt.Sprintf(`{"secret":%q,"op":"take","job":%q}`, videoSecret, j.Key)))
	res, b := videoDo(t, r)
	var out struct {
		Taken VideoTaken `json:"taken"`
	}
	if err := json.Unmarshal(b, &out); err != nil || res.StatusCode != 200 || out.Taken.Code == "" {
		t.Fatal(res.StatusCode, string(b))
	}
	return out.Taken
}

func videoMovie(size int) []byte {
	box := func(kind string, n int) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(n+8)), append([]byte(kind), bytes.Repeat([]byte{7}, n)...)...)
	}
	b := append(box("ftyp", 8), box("moov", 8)...)
	return append(b, box("mdat", size-len(b)-8)...)
}

func TestVideoFromRequestToPage(t *testing.T) {
	srv, cfg := videoServer(t)
	list := func(id string) (int, map[string]any) {
		return videoBot(t, srv, "GET", "/api/ffc/bot/videos?discord_id="+id, "")
	}
	code, out := list("100000000000000001")
	vs, _ := out["videos"].([]any)
	if code != 200 || len(vs) != 2 || out["left"] != 2.0 || out["left_all"] != 9.0 {
		t.Fatal(code, out)
	}
	if v := vs[0].(map[string]any); v["battle"] != 2.0 || v["name"] != "<b>" || v["opponent"] != "Rex" || v["bot"] != false || v["state"] != nil {
		t.Error(v)
	}
	ask := func(id, rec string, battle int) (int, map[string]any) {
		b, _ := json.Marshal(map[string]any{"discord_id": id, "record": rec, "battle": battle})
		return videoBot(t, srv, "POST", "/api/ffc/bot/video", string(b))
	}
	for _, c := range []struct {
		id, rec string
		battle  int
		code    int
	}{{"100000000000000009", videoRec, 1, 404}, {"x", videoRec, 1, 400}, {"100000000000000001", "../" + videoRec, 1, 404}, {"100000000000000001", videoRec, 3, 404},
		{"100000000000000001", videoRec, 0, 404}} {
		if code, out := ask(c.id, c.rec, c.battle); code != c.code {
			t.Errorf("%+v: %d %v", c, code, out)
		}
	}
	code, out = ask("100000000000000001", videoRec, 1)
	v, _ := out["video"].(map[string]any)
	if code != 200 || v["state"] != "waiting" {
		t.Fatal(code, out)
	}
	id := v["id"].(string)
	if code, out := ask("100000000000000002", videoRec, 1); code != 200 || out["video"].(map[string]any)["id"] != id {
		t.Error("the other player gets another video:", code, out)
	}
	page := srv.URL + "/ffc/video/" + id
	res, b := videoGet(t, page)
	if res.StatusCode != 200 || !strings.Contains(string(b), "&lt;b&gt; vs Rex") || strings.Contains(string(b), "<b> vs") || !strings.Contains(string(b), `http-equiv="refresh"`) ||
		!strings.Contains(string(b), "within a few hours") || res.Header.Get("X-Robots-Tag") == "" || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
		t.Error(res.StatusCode, res.Header, string(b))
	}
	if res, _ := videoGet(t, page+"/gaps.mp4"); res.StatusCode != 404 {
		t.Error("a video that is not there:", res.StatusCode)
	}

	for _, body := range []string{`{"op":"take","job":"x"}`, `{"secret":"wrong","op":"take","job":"x"}`} {
		if res, _ := videoDo(t, mustReq("POST", srv.URL+"/api/ffc/admin/videos", body)); res.StatusCode/100 != 4 {
			t.Error("the operator's route without the secret:", res.StatusCode)
		}
	}
	job := videoTake(t, srv, 1)
	if job.Record != videoRec || job.Battle != 1 || job.Job == id || len(job.Versions) != 2 || !job.Until.After(time.Now()) {
		t.Errorf("%+v", job)
	}
	if _, b := videoGet(t, page); !strings.Contains(string(b), "being made") || !strings.Contains(string(b), "usually ready within a few hours") {
		t.Error(string(b))
	}
	if code, out := videoSend(t, srv, job, "GET", "", nil); code != 200 || out["piece_max"] != 8388608.0 {
		t.Error("status", code, out)
	}
	if code, _ := videoSend(t, srv, job, "POST", "/beat", nil); code != 200 {
		t.Error("beat", code)
	}
	if code, _ := videoSend(t, srv, job, "POST", "/done", nil); code != 422 {
		t.Error("done without a file", code)
	}
	movie := videoMovie(5 << 20)
	const half = 3 << 20
	if code, out := videoSend(t, srv, job, "PUT", videoPiece("gaps", 0, movie), movie[:half]); code != 200 || out["have"] != float64(half) || out["complete"] != false {
		t.Error("first piece", code, out)
	}
	if code, out := videoSend(t, srv, job, "PUT", videoPiece("gaps", 0x1000, movie), movie[0x1000:half]); code != 409 || out["error"] != "wrong_offset" || out["have"] != float64(half) {
		t.Error("a piece at the wrong place", code, out)
	}
	if _, out := videoSend(t, srv, job, "GET", "", nil); out["files"].(map[string]any)["gaps"].(map[string]any)["have"] != float64(half) {
		t.Error("status", out)
	}
	if code, out := videoSend(t, srv, job, "PUT", videoPiece("gaps", half, movie), movie[half:]); code != 200 || out["complete"] != true {
		t.Error("last piece", code, out)
	}
	text := []byte("not a video at all")
	if code, out := videoSend(t, srv, job, "PUT", videoPiece("nogaps", 0, text), text); code != 422 || out["error"] != "bad_file" {
		t.Error("text", code, out)
	}
	for _, v := range []string{"other", "..%2Fx", "gaps.mp4"} {
		if code, _ := videoSend(t, srv, job, "PUT", videoPiece(v, 0, text), text); code != 400 {
			t.Error(v, code)
		}
	}
	if j, _, _ := videoStore.Of(videoRec, 1); j.State != replayvideo.Rendering {
		t.Error("shown before it is done:", j.State)
	}
	if code, out = videoSend(t, srv, job, "POST", "/done", nil); code != 200 || out["expires_at"] == nil {
		t.Error("done", code, out)
	}
	// The answer to "done" can get lost: it and the status can be asked for again, and nothing else.
	h := sha256.Sum256(movie)
	if code, st := videoSend(t, srv, job, "GET", "", nil); code != 200 || st["files"].(map[string]any)["gaps"].(map[string]any)["sha256"] != hex.EncodeToString(h[:]) {
		t.Error("status of a ready job", code, st)
	}
	if code, again := videoSend(t, srv, job, "POST", "/done", nil); code != 200 || again["expires_at"] != out["expires_at"] {
		t.Error("done again", code, again, out)
	}
	for _, c := range []struct {
		method, op string
		body       []byte
	}{{"POST", "/beat", nil}, {"POST", "/fail", []byte("{}")}, {"PUT", videoPiece("gaps", 0, movie), movie[:half]}} {
		if code, o := videoSend(t, srv, job, c.method, c.op, c.body); code != 410 {
			t.Error("the job is over:", c.op, code, o)
		}
	}
	if j, _, _ := videoStore.Of(videoRec, 1); j.State != replayvideo.Ready || j.Files["gaps"] != int64(len(movie)) {
		t.Errorf("changed after done: %+v", j)
	}

	_, b = videoGet(t, page)
	if !strings.Contains(string(b), "deleted on <b>") || !strings.Contains(string(b), "(5 MB)") || !strings.Contains(string(b), "Seen from <b>&lt;b&gt;</b>") || strings.Contains(string(b), "nogaps") || strings.Contains(string(b), "refresh") {
		t.Error(string(b))
	}
	res, b = videoGet(t, page+"/gaps.mp4")
	if res.StatusCode != 200 || !bytes.Equal(b, movie) || res.Header.Get("Content-Type") != "video/mp4" || res.Header.Get("Accept-Ranges") != "bytes" {
		t.Error("the video:", res.StatusCode, len(b), res.Header)
	}
	res, b = videoGet(t, page+"/gaps.mp4?dl=1", "Range", "bytes=100-199")
	if res.StatusCode != 206 || !bytes.Equal(b, movie[100:200]) || res.Header.Get("Content-Range") != "bytes 100-199/5242880" ||
		res.Header.Get("Content-Disposition") != `attachment; filename="ffc-battle-2026-12-27-gaps.mp4"` {
		t.Error("a part:", res.StatusCode, len(b), res.Header)
	}
	if res, _ := videoGet(t, page+"/gaps.mp4", "Range", "bytes=99999999-"); res.StatusCode != 416 {
		t.Error("behind the end:", res.StatusCode)
	}
	for _, bad := range []string{"/ffc/video/", "/ffc/video/" + strings.ToUpper(id), "/ffc/video/" + id + "x", "/ffc/video/" + id + "/", "/ffc/video/" + id + "/gaps", "/ffc/video/" + id + "/..%2f..%2fqueue.json",
		"/ffc/video/" + id + "/queue.json", "/ffc/video/..%2f..%2fetc", "/ffc/video/" + job.Job} {
		if res, _ := videoGet(t, srv.URL+bad); res.StatusCode != 404 {
			t.Error(bad, res.StatusCode)
		}
	}
	if r, _ := http.NewRequest("HEAD", srv.URL+"/ffc/video/none", nil); r != nil {
		if res, _ := videoDo(t, r); res.StatusCode != 404 {
			t.Error("HEAD", res.StatusCode)
		}
	}

	cfg.On = false
	for _, p := range []string{"/ffc/video/" + id, "/ffc/video/" + id + "/gaps.mp4", VideoUploadPath + job.Job} {
		if res, _ := videoGet(t, srv.URL+p); res.StatusCode != 404 {
			t.Error("off:", p, res.StatusCode)
		}
	}
	if code, out := list("100000000000000001"); code != 403 || out["error"] != "videos_off" {
		t.Error("off:", code, out)
	}
}

func TestVideoLimitsForPlayers(t *testing.T) {
	srv, cfg := videoServer(t)
	cfg.PerDay = 1
	ask := func(battle int) (int, any) {
		code, out := videoBot(t, srv, "POST", "/api/ffc/bot/video", fmt.Sprintf(`{"discord_id":"100000000000000001","record":%q,"battle":%d}`, videoRec, battle))
		return code, out["error"]
	}
	if code, e := ask(1); code != 200 {
		t.Fatal(code, e)
	}
	if code, e := ask(2); code != 429 || e != "day_full" {
		t.Error(code, e)
	}
	_, out := videoBot(t, srv, "GET", "/api/ffc/bot/videos?discord_id=100000000000000001", "")
	if at, err := time.Parse(time.RFC3339, fmt.Sprint(out["opens_at"])); err != nil || !at.After(time.Now()) || out["left_all"] != 0.0 {
		t.Error(out["opens_at"], err)
	}
	cfg.PerDay, cfg.PerPlayer = 9, 1
	if code, e := ask(2); code != 429 || e != "daily_limit" {
		t.Error(code, e)
	}
	cfg.PerPlayer, cfg.MaxWaiting = 9, 1
	if code, e := ask(2); code != 429 || e != "queue_full" {
		t.Error(code, e)
	}
}

func mustReq(method, url, body string) *http.Request {
	r, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	return r
}

func TestVideoUploadRefusals(t *testing.T) {
	srv, cfg := videoServer(t)
	videoAsk(t, srv, 1)
	videoAsk(t, srv, 2)
	job, second := videoTake(t, srv, 1), videoTake(t, srv, 2)
	send := func(r *http.Request) int { res, _ := videoDo(t, r); return res.StatusCode }
	path := VideoUploadPath + job.Job
	ok := videoSigned(srv, job.Code, "GET", path, nil)
	if code := send(ok); code != 200 {
		t.Fatal(code)
	}
	again := mustReq("GET", ok.URL.String(), "")
	again.Header = ok.Header.Clone()
	for name, r := range map[string]*http.Request{
		"sent twice":         again,
		"unsigned":           mustReq("GET", srv.URL+path, ""),
		"another job's code": videoSigned(srv, second.Code, "GET", path, nil),
		"no such job":        videoSigned(srv, job.Code, "GET", VideoUploadPath+"0123456789abcdef", nil),
		"no job":             videoSigned(srv, "", "GET", VideoUploadPath, nil),
		"a waiting job":      videoSigned(srv, "", "GET", VideoUploadPath+"x/y", nil),
	} {
		if code := send(r); code != 403 {
			t.Error(name, code)
		}
	}
	other := videoSigned(srv, job.Code, "POST", path+"/fail", []byte(`{"why":"a"}`))
	other.Body, other.ContentLength = io.NopCloser(strings.NewReader(`{"why":"b"}`)), 11
	if code := send(other); code != 400 {
		t.Error("another body:", code)
	}
	for op, want := range map[string]int{"/nothing": 404, "": 404} {
		if code, _ := videoSend(t, srv, job, "POST", op, nil); code != want {
			t.Error(op, code)
		}
	}
	if code, _ := videoSend(t, srv, job, "POST", "/beat", bytes.Repeat([]byte(" "), 17<<10)); code != 400 {
		t.Error("a long body:", code)
	}
	if code, _ := videoSend(t, srv, job, "DELETE", "", nil); code != 405 {
		t.Error("DELETE:", code)
	}

	movie := videoMovie(900)
	if code, _ := videoSend(t, srv, job, "PUT", "/gaps?at=x&size=1", movie); code != 413 {
		t.Error("no numbers:", code)
	}
	cfg.FileBytes = 899
	if code, _ := videoSend(t, srv, job, "PUT", videoPiece("gaps", 0, movie), movie); code != 413 {
		t.Error("too big:", code)
	}
	cfg.FileBytes = 1000
	unknown := videoSigned(srv, job.Code, "PUT", path+videoPiece("gaps", 0, movie), movie)
	unknown.ContentLength = -1 // chunked: no announced size
	if code := send(unknown); code != 413 {
		t.Error("no size:", code)
	}
	cut := videoSigned(srv, job.Code, "PUT", path+videoPiece("gaps", 0, movie), movie)
	cut.Body = io.NopCloser(bytes.NewReader(movie[:300])) // the connection ends early
	if res, err := http.DefaultClient.Do(cut); err == nil {
		_ = res.Body.Close()
		t.Error("cut off:", res.StatusCode)
	}
	end := time.Now().Add(5 * time.Second)
	for {
		if code, out := videoSend(t, srv, job, "PUT", videoPiece("gaps", 0, movie), movie); code == 200 {
			break
		} else if time.Now().After(end) {
			t.Fatal("no upload after a cut one:", code, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _ := videoSend(t, srv, second, "POST", "/fail", []byte(`{"why":"`+strings.Repeat("é", 300)+`"}`)); code != 200 {
		t.Error("fail:", code)
	}
	_, out := videoBot(t, srv, "GET", "/api/ffc/bot/videos?discord_id=100000000000000001", "")
	if v := out["videos"].([]any)[0].(map[string]any); v["state"] != "failed" || v["id"] != nil {
		t.Error(v)
	}
}

func TestVideoDownloadsAtOnce(t *testing.T) {
	srv, cfg := videoServer(t)
	id := videoAsk(t, srv, 1)
	job, movie := videoTake(t, srv, 1), videoMovie(8<<20)
	if code, out := videoSend(t, srv, job, "PUT", videoPiece("gaps", 0, movie), movie); code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := videoSend(t, srv, job, "POST", "/done", nil); code != 200 {
		t.Fatal(code)
	}
	videoRate(cfg, 1<<20) // 8 MB take about 7 s
	url := srv.URL + "/ffc/video/" + id + "/gaps.mp4"
	var open []*http.Response
	for range 2 {
		res, err := http.Get(url)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(err, res)
		}
		open = append(open, res)
	}
	if res, _ := videoGet(t, url); res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Error("a third at once:", res.StatusCode)
	}
	if res, _ := videoGet(t, srv.URL+"/ffc/video/"+id); res.StatusCode != 200 {
		t.Error("the page while downloads run:", res.StatusCode)
	}
	for _, r := range open {
		_ = r.Body.Close() // given up by the player
	}
	videoRate(cfg, 1<<30)
	end := time.Now().Add(5 * time.Second)
	for {
		if res, _ := videoGet(t, url, "Range", "bytes=0-9"); res.StatusCode == 206 {
			break
		} else if time.Now().After(end) {
			t.Fatal("the places are not given back:", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The privacy policy speaks about videos only while they are on, in both languages.
func TestPrivacyVideo(t *testing.T) {
	_, cfg := videoServer(t)
	setPrivacy(t, "", false)
	on := ffcPrivacyPage(365)
	cfg.On = false
	off := ffcPrivacyPage(365)
	if strings.Contains(off, "Replay video") || strings.Contains(off, "動画") || strings.Contains(off, "{{") {
		t.Error("in the policy while off")
	}
	if n := len(regexp.MustCompile(`<div class="item"><b>(Replay video|対戦の動画)</b>`).FindAllString(on, -1)); n != 2 || !strings.Contains(on, "the video 3 days") || !strings.Contains(on, "動画は 3 日間") ||
		!strings.Contains(on, "<b>Anyone with the link of a replay video:</b>") || !strings.Contains(on, "<b>対戦の動画のリンクを知っている人：</b>") || strings.Contains(on, "{{") {
		t.Error("missing while on", n)
	}
	if strings.Count(off, "Version 4") != 2 || strings.Contains(off, "Version 5") || strings.Contains(off, "第 5 版") || strings.Count(on, "Version 5") != 2 ||
		strings.Count(on, "第 5 版") != 2 || !strings.Contains(on, "Version 3, December 29") || !strings.Contains(on, "Version 2, December 26") ||
		!strings.Contains(off, "which battle bot you meet, for example in a test") {
		t.Error("the version of the policy")
	}
	cfg.On, cfg.Keep = true, 30*time.Hour
	if p := ffcPrivacyPage(365); !strings.Contains(p, "the video 30 hours") {
		t.Error("30 hours")
	}
	TestPrivacyLanguages(t)
}
