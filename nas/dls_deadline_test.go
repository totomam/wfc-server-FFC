package nas

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcbonus"

	"github.com/jackc/pgx/v4"
)

// Nd time limits (owner 2026-12-02, FFC-DECOMP SEC-144): every Nd action answers or closes within ndAnswerDeadline /
// ndWriteDeadline; these tests shrink the limits and check the handler keeps them.

func shrinkNdDeadlines(t *testing.T, answer, write time.Duration) {
	oa, ow := ndAnswerDeadline, ndWriteDeadline
	ndAnswerDeadline, ndWriteDeadline = answer, write
	t.Cleanup(func() { ndAnswerDeadline, ndWriteDeadline = oa, ow })
}

func ndForm(fields map[string]string) string {
	v := url.Values{}
	for k, s := range fields {
		v.Set(k, common.Base64DwcEncoding.EncodeToString([]byte(s)))
	}
	return v.Encode()
}

func ndPost(t *testing.T, srvURL string, fields map[string]string) (string, time.Duration) {
	t.Helper()
	start := time.Now()
	resp, err := http.Post(srvURL+"/download", "application/x-www-form-urlencoded", strings.NewReader(ndForm(fields)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b), time.Since(start)
}

// stalledLbNames / stalledResults: every database call hangs until release (a database that stopped answering);
// entered gets one value per call, so the test knows the action reached the database before it restores the globals.
type stalledLbNames struct{ entered, release chan struct{} }

func (s stalledLbNames) wait()                                           { s.entered <- struct{}{}; <-s.release }
func (s stalledLbNames) ProfilesOfUser(uint64, string) ([]uint32, error) { s.wait(); return nil, nil }
func (s stalledLbNames) LbNameOf([]uint32) (string, []uint32, error)     { s.wait(); return "", nil, nil }
func (s stalledLbNames) SetLbName([]uint32, string) error                { s.wait(); return nil }

type stalledResults struct{ stalledLbNames }

func (s stalledResults) UserOwnsProfile(uint64, uint32) (bool, error) { s.wait(); return false, nil }
func (s stalledResults) ProfileExists(uint32) (bool, error)           { s.wait(); return false, nil }
func (s stalledResults) StoreMatchReportDetail(database.MatchReport) (database.StoreResult, error) {
	s.wait()
	return database.StoreResult{}, nil
}

// A database call that never returns: the Nd answer still comes at ndAnswerDeadline (the action's error reply).
func TestNdStalledDatabaseAnswersInTime(t *testing.T) {
	shrinkNdDeadlines(t, 300*time.Millisecond, 2*time.Second)
	st := stalledLbNames{make(chan struct{}, 2), make(chan struct{})}
	oldLb, oldRes := lbNameDB, resultDB
	lbNameDB, resultDB = st, stalledResults{st}
	defer func() {
		<-st.entered // both actions read the globals before they stalled
		<-st.entered
		lbNameDB, resultDB = oldLb, oldRes
		close(st.release)
	}()
	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()

	tok := dlsIssueToken(4242)
	got, took := ndPost(t, srv.URL, map[string]string{"action": "lbname", "rhgamecd": "VDEE", "userid": "4242", "token": tok})
	if got != "err" || took > time.Second {
		t.Fatalf("lbname with a stalled database: %q after %v, want \"err\" within 1 s", got, took)
	}
	g := goldenFields(t)
	got, took = ndPost(t, srv.URL, map[string]string{"action": "result", "rhgamecd": "VDEE", "userid": "4242", "token": tok,
		"attr1": string(g["attr1"]), "attr2": string(g["attr2"])})
	if got != "err db" || took > time.Second {
		t.Fatalf("result with a stalled database: %q after %v, want \"err db\" within 1 s", got, took)
	}
}

// The news source (API pool) stalls: hub / count still answer in time, without generated items, and the stalled call
// is not started again for the same console while it runs.
func TestNdStalledNewsAnswersInTime(t *testing.T) {
	shrinkNdDeadlines(t, 300*time.Millisecond, 2*time.Second)
	oldDir, oldSrc := dlcDir, ffcbonus.NewsSource
	dlcDir = t.TempDir()
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	ffcbonus.NewsSource = func(gamecd string, userID uint64) []ffcbonus.NewsItem {
		mu.Lock()
		calls++
		mu.Unlock()
		<-release
		return nil
	}
	defer func() {
		newsMu.Lock()
		var running []*newsCall
		for _, c := range newsCalls {
			running = append(running, c)
		}
		newsMu.Unlock()
		close(release)
		for _, c := range running { // the stalled call ends before the next test touches the news globals
			<-c.done
		}
		dlcDir, ffcbonus.NewsSource = oldDir, oldSrc
	}()
	newsMu.Lock()
	newsCache = map[string]newsEntry{}
	newsMu.Unlock()
	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()

	f := map[string]string{"action": "count", "rhgamecd": "VDEE", "userid": "4242", "token": dlsIssueToken(4242)}
	for i := 0; i < 3; i++ {
		got, took := ndPost(t, srv.URL, f)
		if got != "0\x00" || took > time.Second {
			t.Fatalf("count with a stalled news source: %q after %v", got, took)
		}
	}
	f["action"], f["attr1"] = "hub", "mail"
	if got, took := ndPost(t, srv.URL, f); !strings.HasPrefix(got, "MAIL & NEWS") || took > time.Second {
		t.Fatalf("hub with a stalled news source: %q after %v", got, took)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("news source started %d times for one console, want 1", calls)
	}
}

// A local file that would block a reader (a FIFO with no writer) is refused at once, never read.
func TestNdBlockingFileRefused(t *testing.T) {
	shrinkNdDeadlines(t, 2*time.Second, 3*time.Second)
	oldBoot := bootDir
	bootDir = t.TempDir()
	defer func() { bootDir = oldBoot }()
	if err := syscall.Mkfifo(bootDir+"/VDEE.bin", 0o644); err != nil {
		t.Skip("mkfifo:", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()
	got, took := ndPost(t, srv.URL, map[string]string{"action": "boot", "rhgamecd": "VDEE"})
	if got != "NONE" || took > 500*time.Millisecond {
		t.Fatalf("boot manifest = FIFO: %q after %v, want NONE at once", got, took)
	}
}

// A client that stops reading a large Nd reply is closed at ndWriteDeadline; the handler does not stay blocked.
func TestNdSlowReaderClosed(t *testing.T) {
	shrinkNdDeadlines(t, time.Second, 500*time.Millisecond)
	dlsActions["bigtest"] = func(context.Context, string, map[string][]byte) []byte { return make([]byte, 64<<20) }
	defer delete(dlsActions, "bigtest")
	handlerDone := make(chan time.Time, 1)
	closed := make(chan time.Time, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleDownloadEndpoint(w, r)
		handlerDone <- time.Now()
	}))
	srv.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if s == http.StateClosed {
			closed <- time.Now()
		}
	}
	srv.Start()
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.(*net.TCPConn).SetReadBuffer(4096)
	body := ndForm(map[string]string{"action": "bigtest", "rhgamecd": "VDEE"})
	start := time.Now()
	if _, err := io.WriteString(conn, "POST /download HTTP/1.1\r\nHost: x\r\nContent-Type: application/x-www-form-urlencoded\r\n"+
		"Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); err != nil {
		t.Fatal(err)
	}
	// Read nothing: the reply can't fit in the socket buffers.
	select {
	case at := <-handlerDone:
		if d := at.Sub(start); d > 2*time.Second {
			t.Fatalf("handler returned after %v, want ~ndWriteDeadline (500 ms)", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler still writing to a client that stopped reading")
	}
	select {
	case at := <-closed:
		if d := at.Sub(start); d > 2*time.Second {
			t.Fatalf("server closed the connection %v after the request, want ~ndWriteDeadline", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not close the connection")
	}
}

// A client that sends part of its request and stalls is closed by the NAS ReadTimeout, before the handler runs.
func TestNdSlowSenderClosed(t *testing.T) {
	old := nasReadTimeout
	nasReadTimeout = 300 * time.Millisecond
	defer func() { nasReadTimeout = old }()
	s := newNASServer("", http.HandlerFunc(handleDownloadEndpoint))
	srv := httptest.NewUnstartedServer(s.Handler)
	srv.Config = s
	srv.Start()
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := time.Now()
	if _, err := io.WriteString(conn, "POST /download HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\naction="); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.Copy(io.Discard, conn) // ends when the server closes
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("stalled sender held the connection %v, want ~ReadTimeout (300 ms)", d)
	}
}

// Live Postgres (FFC_TEST_PG=1, local wwfc/CHANGEME@127.0.0.1): with the real NAS pool limits (ndDBBounds), an lbname
// request whose query waits on a lock held by another session answers "err" within the 10 s Nd limit.
func TestNdPostgresLockStall(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	cfg := common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"}
	db := database.StartBounded(cfg, ndDBBounds)
	defer db.Close()
	old := lbNameDB
	lbNameDB = &db
	defer func() { lbNameDB = old }()

	holder, err := pgx.Connect(context.Background(), "postgres://wwfc:CHANGEME@127.0.0.1/wwfc")
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close(context.Background())
	tx, err := holder.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), `LOCK TABLE users IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(handleDownloadEndpoint))
	defer srv.Close()
	got, took := ndPost(t, srv.URL, map[string]string{"action": "lbname", "rhgamecd": "VDEE", "userid": "4242", "token": dlsIssueToken(4242)})
	if got != "err" || took > 10*time.Second {
		t.Fatalf("lbname behind a held lock: %q after %v, want \"err\" within 10 s", got, took)
	}
	t.Logf("lbname behind a held lock: %q after %v (lock_timeout %v)", got, took.Round(time.Millisecond), ndDBBounds.Lock)
}
