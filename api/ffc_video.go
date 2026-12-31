package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wwfc/battlebot"
	"wwfc/database"
	"wwfc/ffclimit"
	"wwfc/logging"
	"wwfc/relay"
	"wwfc/replayvideo"
)

// Replay videos (batch 178, package replayvideo; FFC.md "Replay videos"). Off unless replay_videos is true: then every route below
// answers 404.
//
//   GET  /ffc/video/<id>                      the players' page
//   GET  /ffc/video/<id>/<version>.mp4        the video (Range; ?dl=1 = as a file)
//   GET  /api/ffc/bot/videos?discord_id=X     a linked player's last battles and their videos (loopback, bot key)
//   POST /api/ffc/bot/video {"discord_id","record","battle"}   ask for one
//   POST /api/ffc/admin/videos {"secret","op":"take"|"give-up","job",...}   the operator (loopback; "wwfc replay-videos")
//
// From the machine that made a video, every request signed with the job's one-time code (replayvideo/sign.go):
//   GET  /api/ffc/video-upload/<job>                                 what has arrived
//   PUT  /api/ffc/video-upload/<job>/<version>?at=N&size=N&sha256=H  the next piece of a file, up to 8 MB
//   POST /api/ffc/video-upload/<job>/done                            show the video
//   POST /api/ffc/video-upload/<job>/beat                            it still works on it
//   POST /api/ffc/video-upload/<job>/fail {"why"}                    it can't be made

const (
	videoPagePath = "/ffc/video/"
	// VideoUploadPath takes bodies of up to VideoPieceMax, more than the other routes.
	VideoUploadPath = "/api/ffc/video-upload/"
	VideoPieceMax   = replayvideo.PieceMax

	videoSmallBody = 16 << 10
	videoListed    = 10
	videoReadStep  = 30 * time.Second // an upload that brings nothing for this long is over
	videoPieceTime = 10 * time.Minute // and no piece takes longer than this
)

var (
	videoStore    = replayvideo.Videos
	videoGate     replayvideo.Gate
	videoPace     replayvideo.Pace
	videoVerifier = func() func() *replayvideo.Verifier { // made when the server starts, not at the first request: that one is from before it
		v := replayvideo.NewVerifier(time.Now)
		return func() *replayvideo.Verifier { return v }
	}()
	videoStop chan struct{}
	// A test replaces them.
	videoRecords = func() string { return relay.RecordDir }
	videoIsBot   = battlebot.ValidBotPID
)

func startVideos() {
	if videoStop == nil {
		videoStop = make(chan struct{})
		go videoStore.Run(videoStop)
	}
	videoVerifier() // its start time is the server's
}

func stopVideos() {
	if videoStop != nil {
		close(videoStop)
		videoStop = nil
	}
}

// ---- the bot

type botVideo struct {
	Record  string     `json:"record"`
	Battle  int        `json:"battle"`
	Started time.Time  `json:"started_at"`
	Name    string     `json:"name"`     // the player's
	Other   string     `json:"opponent"` // the other player's
	Bot     bool       `json:"bot"`
	State   string     `json:"state,omitempty"` // "" = nobody asked yet
	ID      string     `json:"id,omitempty"`    // only for a video that can still be opened
	Ahead   int        `json:"ahead,omitempty"`
	Expires *time.Time `json:"expires_at,omitempty"`
}

// videoBattles: the last battles of every profile linked to a Discord account.
// skipped: there was one that can't be a video yet (Japanese version).
func videoBattles(w http.ResponseWriter, discordID string) (es []replayvideo.Entry, skipped, ok bool) {
	if !videoStore.Settings().On {
		replyError(w, http.StatusForbidden, "videos_off")
		return nil, false, false
	}
	if !database.ValidDiscordID(discordID) {
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return nil, false, false
	}
	ps, err := botDB.DiscordProfiles(discordID)
	if err != nil {
		replyError(w, http.StatusInternalServerError, "database_error")
		return nil, false, false
	}
	mine := map[uint32]bool{}
	for _, p := range ps {
		if p.DiscordID == discordID && !videoIsBot(p.ProfileID) {
			mine[p.ProfileID] = true
		}
	}
	if len(mine) == 0 {
		replyError(w, http.StatusNotFound, "not_linked")
		return nil, false, false
	}
	es, skipped, err = replayvideo.Battles(videoRecords(), mine, videoListed, videoStore.Settings().JP, videoIsBot)
	if err != nil {
		logging.Error("VIDEO", "Records can't be listed:", err)
		replyError(w, http.StatusInternalServerError, "records_error")
		return nil, false, false
	}
	return es, skipped, true
}

func videoFor(e replayvideo.Entry, j replayvideo.Job, ahead int, asked bool) botVideo {
	v := botVideo{Record: e.Record, Battle: e.Battle, Started: e.Started, Name: e.Names[e.Mine], Other: e.Names[1-e.Mine], Bot: e.Bot}
	if !asked {
		return v
	}
	v.State = j.State
	switch j.State {
	case replayvideo.Waiting, replayvideo.Rendering:
		v.ID, v.Ahead = j.ID, ahead
	case replayvideo.Ready:
		v.ID, v.Expires = j.ID, &j.Expires
	}
	return v
}

func HandleFFCBotVideos(w http.ResponseWriter, r *http.Request) {
	if !botGet(w, r) {
		return
	}
	id := r.URL.Query().Get("discord_id")
	es, skipped, ok := videoBattles(w, id)
	if !ok {
		return
	}
	out := []botVideo{}
	for _, e := range es {
		j, ahead, asked := videoStore.Of(e.Record, e.Battle)
		out = append(out, videoFor(e, j, ahead, asked))
	}
	s := videoStore.Settings()
	own, all, reset := videoStore.Left(id)
	replyOK(w, map[string]any{"videos": out, "left": own, "left_all": all, "opens_at": reset, "jp_skipped": skipped, "hours": int(s.Keep.Hours())})
}

func HandleFFCBotVideo(w http.ResponseWriter, r *http.Request) {
	var q struct {
		DiscordID string `json:"discord_id"`
		Record    string `json:"record"`
		Battle    int    `json:"battle"`
	}
	if !botReadJSON(w, r, &q) {
		return
	}
	es, _, ok := videoBattles(w, q.DiscordID)
	if !ok {
		return
	}
	for _, e := range es { // only a battle of the player's own list
		if e.Record != q.Record || e.Battle != q.Battle {
			continue
		}
		j, ahead, err := videoStore.Request(q.DiscordID, e)
		switch {
		case errors.Is(err, replayvideo.ErrLimit):
			replyError(w, http.StatusTooManyRequests, "daily_limit")
		case errors.Is(err, replayvideo.ErrDay):
			replyError(w, http.StatusTooManyRequests, "day_full")
		case errors.Is(err, replayvideo.ErrFull):
			replyError(w, http.StatusTooManyRequests, "queue_full")
		case errors.Is(err, replayvideo.ErrOff):
			replyError(w, http.StatusForbidden, "videos_off")
		case err != nil:
			replyError(w, http.StatusInternalServerError, "not_saved")
		default:
			replyOK(w, map[string]any{"video": videoFor(e, j, ahead, true)})
		}
		return
	}
	replyError(w, http.StatusNotFound, "no_such_battle")
}

// ---- the operator

type videoAdminRequest struct {
	AuthInfo
	Op    string `json:"op"`
	Job   string `json:"job"`
	Again bool   `json:"again"`
	Why   string `json:"why"`
}

// VideoTaken is what the operator gets for a job: enough to make the video and to upload it. The code is for this job only.
type VideoTaken struct {
	Job      string    `json:"job"`
	Code     string    `json:"code"`
	Record   string    `json:"record"`
	Battle   int       `json:"battle"`
	Versions []string  `json:"versions"`
	Until    time.Time `json:"until"`
}

// HandleFFCAdminVideos is for the command "wwfc replay-videos" on the server itself.
func HandleFFCAdminVideos(w http.ResponseWriter, r *http.Request) {
	var q videoAdminRequest
	if parsePost(r, w, &q, RoleAdmin) != nil {
		return
	}
	var err error
	switch q.Op {
	case "take":
		var j replayvideo.Job
		if j, err = videoStore.Take(q.Job, q.Again); err == nil {
			replyOK(w, map[string]any{"taken": VideoTaken{Job: j.Key, Code: j.Code, Record: j.Record, Battle: j.Battle, Versions: replayvideo.Versions, Until: j.LeaseEnd}})
			return
		}
	case "give-up":
		if err = videoStore.GiveUp(q.Job, cutText(q.Why, 200)); err == nil {
			replyOK(w, nil)
			return
		}
	default:
		replyError(w, http.StatusBadRequest, APIErrorInvalidQuery)
		return
	}
	switch {
	case errors.Is(err, replayvideo.ErrOff):
		replyError(w, http.StatusForbidden, "videos_off")
	case errors.Is(err, replayvideo.ErrJob):
		replyError(w, http.StatusNotFound, "no_such_job")
	case errors.Is(err, replayvideo.ErrBusy):
		replyError(w, http.StatusConflict, "upload_running")
	default:
		replyError(w, http.StatusInternalServerError, "not_saved")
	}
}

func cutText(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}

// ---- the uploads

var videoErrors = []struct {
	err    error
	status int
	word   string
}{
	{replayvideo.ErrLease, http.StatusGone, "job_over"},
	{replayvideo.ErrBusy, http.StatusServiceUnavailable, "upload_running"},
	{replayvideo.ErrOffset, http.StatusConflict, "wrong_offset"},
	{replayvideo.ErrTooBig, http.StatusRequestEntityTooLarge, "bad_size"},
	{replayvideo.ErrRoom, http.StatusInsufficientStorage, "no_room"},
	{replayvideo.ErrVersion, http.StatusBadRequest, "bad_version"},
	{replayvideo.ErrPiece, http.StatusBadRequest, "bad_piece"},
	{replayvideo.ErrFile, http.StatusUnprocessableEntity, "bad_file"},
}

// HandleFFCVideoUpload is every upload route. A request that isn't signed with the code of a job that is being made gets 403.
func HandleFFCVideoUpload(w http.ResponseWriter, r *http.Request) {
	if !videoStore.Settings().On {
		http.NotFound(w, r)
		return
	}
	if !ffclimit.Allow(ffclimit.VideoUpload, ffclimit.IPOf(r.RemoteAddr)) {
		w.Header().Set("Retry-After", "10")
		replyError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	key, op, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, VideoUploadPath), "/")
	j, _ := videoStore.Making(key)
	nonce, sum, err := videoVerifier().Check(j.Code, r)
	if err != nil {
		w.Header().Set("Connection", "close")
		replyError(w, http.StatusForbidden, "bad_signature")
		return
	}
	reply := func(status int, v any) {
		b, _ := json.Marshal(v)
		h := sha256.Sum256(b)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(replayvideo.HeaderSignature, replayvideo.SignReply(j.Code, nonce, status, hex.EncodeToString(h[:])))
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(videoReadStep))
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}
	fail := func(err error, have int64) {
		status, word := http.StatusInternalServerError, "server_error"
		for _, c := range videoErrors {
			if errors.Is(err, c.err) {
				status, word = c.status, c.word
			}
		}
		reply(status, map[string]any{"error": word, "have": have})
	}
	if r.Method == http.MethodPut {
		q := r.URL.Query()
		at, errA := strconv.ParseInt(q.Get("at"), 10, 64)
		size, errB := strconv.ParseInt(q.Get("size"), 10, 64)
		if errA != nil || errB != nil {
			w.Header().Set("Connection", "close")
			fail(replayvideo.ErrTooBig, 0)
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Now().Add(videoPieceTime + videoReadStep))
		have, err := videoStore.Put(replayvideo.Piece{Key: key, Code: j.Code, Version: op, At: at, Length: r.ContentLength, Size: size, Sum: q.Get("sha256"), BodySum: sum},
			&slowReader{r.Body, rc, time.Now().Add(videoPieceTime)})
		if err != nil {
			w.Header().Set("Connection", "close") // the rest of the piece is not read
			fail(err, have)
			return
		}
		reply(http.StatusOK, map[string]any{"have": have, "complete": have == size})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, videoSmallBody+1))
	if h := sha256.Sum256(body); err != nil || len(body) > videoSmallBody || hex.EncodeToString(h[:]) != sum {
		reply(http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if r.Method == http.MethodGet && op == "" {
		files := map[string]any{}
		for _, v := range replayvideo.Versions {
			if n, ok := j.Files[v]; ok {
				files[v] = map[string]any{"have": n, "size": n, "sha256": j.Sums[v], "complete": true}
			} else {
				p := j.Parts[v]
				files[v] = map[string]any{"have": p.Have, "size": p.Size, "sha256": p.Sum, "complete": false}
			}
		}
		reply(http.StatusOK, map[string]any{"files": files, "piece_max": replayvideo.PieceMax, "file_max": videoStore.Settings().FileBytes, "until": j.LeaseEnd})
		return
	}
	if r.Method != http.MethodPost {
		reply(http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	switch op {
	case "beat":
		err = videoStore.Beat(key, j.Code)
	case "fail":
		var q struct {
			Why string `json:"why"`
		}
		_ = json.Unmarshal(body, &q)
		err = videoStore.Fail(key, j.Code, cutText(q.Why, 200))
	case "done":
		var until time.Time
		if until, err = videoStore.Done(key, j.Code); err == nil {
			reply(http.StatusOK, map[string]any{"success": true, "expires_at": until})
			return
		}
	default:
		reply(http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil {
		fail(err, 0)
		return
	}
	reply(http.StatusOK, map[string]bool{"success": true})
}

// slowReader gives a body its time as long as something comes: the server's usual limit is 10 seconds for a whole request.
type slowReader struct {
	r   io.Reader
	rc  *http.ResponseController
	end time.Time
}

func (s *slowReader) Read(b []byte) (int, error) {
	if time.Now().After(s.end) {
		return 0, io.ErrUnexpectedEOF
	}
	_ = s.rc.SetReadDeadline(time.Now().Add(videoReadStep))
	return s.r.Read(b)
}

// ---- the players' page

func HandleFFCVideo(w http.ResponseWriter, r *http.Request) {
	if !staticPageMethodOK(w, r) {
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Cache-Control", "private, no-store")
	id, file, isFile := strings.Cut(strings.TrimPrefix(r.URL.Path, videoPagePath), "/")
	if isFile {
		version, ok := strings.CutSuffix(file, ".mp4")
		if !ok {
			videoNotFound(w, r)
			return
		}
		serveVideo(w, r, id, version)
		return
	}
	j, ahead, ok := videoStore.Get(id)
	if !ok {
		videoNotFound(w, r)
		return
	}
	writeStaticPage(w, r, withSourceFooter(videoPage(j, ahead)), "default-src 'none'; style-src 'unsafe-inline'; media-src 'self'; frame-ancestors 'none'")
}

func videoNotFound(w http.ResponseWriter, r *http.Request) {
	if !videoStore.Settings().On {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w = statusWriter{w, http.StatusNotFound}
	writeStaticPage(w, r, videoGonePage, "default-src 'none'; style-src 'unsafe-inline'")
}

// statusWriter sends a page with another status.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s statusWriter) Write(b []byte) (int, error) {
	s.ResponseWriter.WriteHeader(s.status)
	return s.ResponseWriter.Write(b)
}

func serveVideo(w http.ResponseWriter, r *http.Request, id, version string) {
	f, j, err := videoStore.Open(id, version)
	if err != nil {
		videoNotFound(w, r)
		return
	}
	defer f.Close()
	cfg := videoStore.Settings()
	leave, ok := videoGate.Enter(ffclimit.IPv6KeyBy64(ffcClientIP(r)), cfg.Downloads, cfg.DownsEach)
	if !ok {
		w.Header().Set("Retry-After", "10")
		http.Error(w, "Too many downloads at the moment. Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	defer leave()
	h := w.Header()
	h.Set("Content-Type", "video/mp4")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("ETag", `"`+j.Key+"-"+version+"-"+strconv.FormatInt(j.Files[version], 10)+`"`)
	if r.URL.Query().Get("dl") == "1" {
		h.Set("Content-Disposition", `attachment; filename="ffc-battle-`+j.Started.Format("2006-01-02")+"-"+version+`.mp4"`)
	}
	out := replayvideo.Writer{ResponseWriter: w, Ctx: r.Context(), Pace: &videoPace, Rate: func() int64 { return videoStore.Settings().BytesPerSec }}
	http.ServeContent(out, r, "", j.Finished, f)
}
