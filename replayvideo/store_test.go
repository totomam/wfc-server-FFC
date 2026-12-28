package replayvideo

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testLease = 3 * time.Hour

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func testStore(t *testing.T) (*Store, *Settings, *clock) {
	cfg := &Settings{On: true, Keep: 72 * time.Hour, MaxBytes: 1000, FileBytes: 500, PerDay: 99, PerPlayer: 2, MaxWaiting: 3, Lease: testLease}
	c := &clock{time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	return &Store{Dir: filepath.Join(t.TempDir(), "videos"), Settings: func() Settings { return *cfg }, Now: c.now,
		Free: func(string) (int64, error) { return 10 << 30, nil }}, cfg, c
}

func box(kind string, n int) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(n+8)), append([]byte(kind), make([]byte, n)...)...)
}

// movie is the smallest file that passes as an MP4, size bytes long.
func movie(size int) []byte {
	b := append(box("ftyp", 8), box("moov", 8)...)
	return append(b, box("mdat", size-len(b)-8)...)
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func piece(j Job, v string, at, n int, whole []byte) (Piece, []byte) {
	b := whole[at : at+n]
	return Piece{Key: j.Key, Code: j.Code, Version: v, At: int64(at), Length: int64(n), Size: int64(len(whole)), Sum: sum(whole), BodySum: sum(b)}, b
}

func putPiece(s *Store, j Job, v string, at, n int, whole []byte) (int64, error) {
	p, b := piece(j, v, at, n, whole)
	return s.Put(p, bytes.NewReader(b))
}

func put(s *Store, j Job, v string, b []byte) error {
	_, err := putPiece(s, j, v, 0, len(b), b)
	return err
}

// take starts the job of battle n.
func take(t *testing.T, s *Store, n int) Job {
	t.Helper()
	j, _, _ := s.Of(recName, n)
	j, err := s.Take(j.Key, false)
	if err != nil || j.State != Rendering || !hashForm.MatchString(j.Code) {
		t.Fatal("take", n, j, err)
	}
	return j
}

func entry(n int) Entry {
	return Entry{Record: recName, Battle: n, Names: [2]string{"A", "B"}}
}

// make asks for battle n and makes its video.
func made(t *testing.T, s *Store, who string, n, size int) Job {
	t.Helper()
	if _, _, err := s.Request(who, entry(n)); err != nil {
		t.Fatal(err)
	}
	j := take(t, s, n)
	if err := put(s, j, "gaps", movie(size)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Done(j.Key, j.Code); err != nil {
		t.Fatal(err)
	}
	j, _, _ = s.Of(recName, n)
	return j
}

func TestQueue(t *testing.T) {
	s, cfg, c := testStore(t)
	a, ahead, err := s.Request("p1", entry(1))
	if err != nil || ahead != 0 || a.State != Waiting || !idForm.MatchString(a.ID) || a.Key == a.ID {
		t.Fatal(a, ahead, err)
	}
	if b, _, err := s.Request("p2", entry(1)); err != nil || b.ID != a.ID || len(b.Asked) != 2 {
		t.Error("the same battle twice:", b, err)
	}
	if b, _, err := s.Request("p1", entry(1)); err != nil || len(b.Asked) != 2 {
		t.Error("the same player twice:", b, err)
	}
	if _, ahead, err := s.Request("p1", entry(2)); err != nil || ahead != 1 {
		t.Error(ahead, err)
	}
	if _, _, err := s.Request("p1", entry(3)); err != ErrLimit || left(s, "p1") != 0 || left(s, "p2") != 2 {
		t.Error("daily limit:", err, left(s, "p1"), left(s, "p2"))
	}
	if _, _, err := s.Request("p2", entry(3)); err != nil {
		t.Error(err)
	}
	if _, _, err := s.Request("p3", entry(4)); err != ErrFull {
		t.Error("full:", err)
	}
	c.t = c.t.Add(25 * time.Hour)
	cfg.MaxWaiting = 10
	if _, _, err := s.Request("p1", entry(4)); err != nil {
		t.Error("the next day:", err)
	}
	cfg.On = false
	if _, _, err := s.Request("p9", entry(5)); err != ErrOff {
		t.Error("off:", err)
	}
	if _, _, ok := s.Get(a.ID); ok {
		t.Error("found while off")
	}
}

func TestLease(t *testing.T) {
	s, _, c := testStore(t)
	if _, err := s.Take("0123456789abcdef", false); err != ErrJob {
		t.Fatal("a job from nowhere")
	}
	_, _, _ = s.Request("p1", entry(1))
	first := take(t, s, 1)
	if _, err := s.Take(first.Key, false); err != ErrJob {
		t.Error("taken twice:", err)
	}
	c.t = c.t.Add(testLease - time.Minute)
	if err := s.Beat(first.Key, first.Code); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(testLease - time.Minute)
	if err := put(s, first, "gaps", movie(100)); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"", "x", first.Key} {
		if s.Beat(first.Key, l) != ErrLease || s.Fail(first.Key, l, "") != ErrLease {
			t.Error("code", l)
		}
	}
	again, err := s.Take(first.Key, true)
	if err != nil || again.Code == first.Code || len(again.Files) != 0 || again.Attempts != 1 {
		t.Fatal(again, err)
	}
	if _, err := os.Stat(s.file(&first, "gaps")); !os.IsNotExist(err) {
		t.Error("the first machine's file is still there")
	}
	if put(s, first, "gaps", movie(100)) != ErrLease {
		t.Error("the old code still works")
	}
	c.t = c.t.Add(testLease + time.Minute) // nothing came
	if _, ok := s.Making(first.Key); ok {
		t.Error("still being made")
	}
	if second := take(t, s, 1); second.Attempts != 2 {
		t.Error(second.Attempts)
	}
	c.t = c.t.Add(testLease + time.Minute)
	take(t, s, 1)
	c.t = c.t.Add(testLease + time.Minute)
	if j, _, _ := s.Of(recName, 1); j.State != Failed {
		t.Error("after three attempts:", j.State)
	}
	if j, _, err := s.Request("p1", entry(1)); err != nil || j.State != Waiting || j.ID == first.ID {
		t.Error("asking again after a failure:", j, err)
	}
	last := take(t, s, 1)
	if _, err := s.Done(last.Key, last.Code); err != ErrFile {
		t.Error("ready without a file:", err)
	}
	if err := s.Fail(last.Key, last.Code, "no\nroom"); err != nil {
		t.Error(err)
	}
	_, _, _ = s.Request("p1", entry(1))
	j, _, _ := s.Of(recName, 1)
	if err := s.GiveUp(j.Key, "x"); err != nil || s.GiveUp(j.Key, "x") != ErrJob {
		t.Error("give up:", err)
	}
}

func TestPieces(t *testing.T) {
	s, cfg, _ := testStore(t)
	_, _, _ = s.Request("p1", entry(1))
	j := take(t, s, 1)
	good := movie(200)
	for name, c := range map[string]struct {
		change func(*Piece)
		want   error
	}{
		"path":          {func(p *Piece) { p.Version = "../x" }, ErrVersion},
		"no version":    {func(p *Piece) { p.Version = "" }, ErrVersion},
		"big file":      {func(p *Piece) { p.Size = 501 }, ErrTooBig},
		"no size":       {func(p *Piece) { p.Length = -1 }, ErrTooBig},
		"empty":         {func(p *Piece) { p.Length = 0 }, ErrTooBig},
		"big piece":     {func(p *Piece) { p.Length = PieceMax + 1 }, ErrTooBig},
		"before 0":      {func(p *Piece) { p.At = -1 }, ErrTooBig},
		"behind end":    {func(p *Piece) { p.At = 150 }, ErrTooBig},
		"no sum":        {func(p *Piece) { p.Sum = "x" }, ErrFile},
		"another job":   {func(p *Piece) { p.Key = "0123456789abcdef" }, ErrLease},
		"another code":  {func(p *Piece) { p.Code = "" }, ErrLease},
		"not the first": {func(p *Piece) { p.At = 50 }, ErrOffset},
		"another body":  {func(p *Piece) { p.BodySum = sum(nil) }, ErrPiece},
		"shorter body":  {func(p *Piece) { p.Length = 101 }, ErrPiece},
		"longer body":   {func(p *Piece) { p.Length = 99 }, ErrPiece},
	} {
		p, b := piece(j, "gaps", 0, 100, good)
		c.change(&p)
		if have, err := s.Put(p, bytes.NewReader(b)); err != c.want || have != 0 {
			t.Errorf("%s: %d %v", name, have, err)
		}
	}
	step := func(at, n int, want int64, werr error) {
		t.Helper()
		if have, err := putPiece(s, j, "gaps", at, n, good); have != want || err != werr {
			t.Errorf("piece %d+%d: %d %v", at, n, have, err)
		}
	}
	step(0, 60, 60, nil)
	step(100, 50, 60, ErrOffset) // a hole
	step(0, 60, 60, nil)         // from the start again
	step(60, 60, 120, nil)
	step(60, 60, 120, ErrOffset) // sent twice: the answer was lost
	p, _ := piece(j, "gaps", 120, 80, good)
	if have, err := s.Put(p, bytes.NewReader(good[120:150])); have != 120 || err != ErrPiece { // the line broke
		t.Error("cut off:", have, err)
	}
	other := movie(201)
	if have, err := putPiece(s, j, "gaps", 120, 81, other); have != 120 || err != ErrOffset {
		t.Error("the rest of another file:", have, err)
	}
	if m, _ := s.Making(j.Key); m.Parts["gaps"].Have != 120 || len(m.Files) != 0 {
		t.Error(m.Parts, m.Files)
	}
	step(120, 80, 200, nil)
	if b, err := os.ReadFile(s.file(&j, "gaps")); err != nil || !bytes.Equal(b, good) {
		t.Error("the file:", err)
	}
	if m, _ := s.Making(j.Key); m.Files["gaps"] != 200 || len(m.Parts) != 0 || m.State != Rendering {
		t.Error(m)
	}

	for name, b := range map[string][]byte{"text": bytes.Repeat([]byte("x"), 200), "cut": good[:150], "no moov": append(box("ftyp", 8), box("mdat", 8)...),
		"longer than its boxes": append(bytes.Clone(good), 1, 2, 3), "box of nothing": append(box("ftyp", 8), 0, 0, 0, 4, 'm', 'o', 'o', 'v')} {
		if err := put(s, j, "nogaps", b); err != ErrFile {
			t.Errorf("%s: %v", name, err)
		}
	}
	p, b := piece(j, "nogaps", 0, 200, good)
	p.Sum = sum(b[:1])
	if have, err := s.Put(p, bytes.NewReader(b)); err != ErrFile || have != 0 {
		t.Error("not the announced file:", have, err)
	}
	if es, _ := os.ReadDir(s.Dir); len(es) != 2 {
		t.Error("left over:", es)
	}

	s.Free = func(string) (int64, error) { return freeMin + 199, nil }
	if put(s, j, "nogaps", good) != ErrRoom {
		t.Error("a full disk")
	}
	s.Free = func(string) (int64, error) { return freeMin + 200, nil }
	if err := put(s, j, "nogaps", good); err != nil {
		t.Error(err)
	}
	s.Free = func(string) (int64, error) { return 10 << 30, nil }
	if err := put(s, j, "gaps", movie(300)); err != nil {
		t.Error("the same version again:", err)
	}
	cfg.MaxBytes = 400
	if put(s, j, "gaps", movie(300)) != ErrRoom {
		t.Error("over the limit of all videos")
	}
	if st, err := os.Stat(s.file(&j, "gaps")); err != nil || st.Size() != 300 || st.Mode().Perm() != 0o600 {
		t.Error("the old file has to stay:", st, err)
	}
	cfg.MaxBytes = 1000
	_, _ = putPiece(s, j, "gaps", 0, 60, good) // begun again and not finished
	if _, err := s.Done(j.Key, j.Code); err != nil {
		t.Error(err)
	}
	if m, _, _ := s.Of(recName, 1); len(m.Files) != 1 || m.Files["nogaps"] != 200 || len(m.Parts) != 0 {
		t.Error("only the whole one is shown:", m)
	}
	if es, _ := os.ReadDir(s.Dir); len(es) != 2 {
		t.Error("left over:", es)
	}
}

type blocked struct{ start, end chan struct{} }

func (b blocked) Read([]byte) (int, error) {
	close(b.start)
	<-b.end
	return 0, os.ErrClosed
}

// While a piece comes in, nothing else changes its job.
func TestOnePieceAtATime(t *testing.T) {
	s, _, _ := testStore(t)
	_, _, _ = s.Request("p1", entry(1))
	j := take(t, s, 1)
	p, _ := piece(j, "gaps", 0, 100, movie(100))
	b, done := blocked{make(chan struct{}), make(chan struct{})}, make(chan error)
	go func() { _, err := s.Put(p, b); done <- err }()
	<-b.start
	s.Clean()
	if put(s, j, "nogaps", movie(100)) != ErrBusy || s.Fail(j.Key, j.Code, "") != ErrBusy || s.GiveUp(j.Key, "") != ErrBusy {
		t.Error("changed during an upload")
	}
	if _, err := s.Take(j.Key, true); err != ErrBusy {
		t.Error(err)
	}
	if _, err := s.Done(j.Key, j.Code); err != ErrBusy {
		t.Error(err)
	}
	close(b.end)
	if err := <-done; err != ErrPiece {
		t.Error(err)
	}
	if err := put(s, j, "nogaps", movie(100)); err != nil {
		t.Error("after it:", err)
	}
}

func TestRoomAndExpiry(t *testing.T) {
	s, cfg, c := testStore(t)
	cfg.PerPlayer = 9
	a := made(t, s, "p1", 1, 400)
	c.t = c.t.Add(time.Hour)
	b := made(t, s, "p1", 2, 400)
	if _, _, ok := s.Get(a.ID); !ok || !a.Expires.Equal(a.Finished.Add(72*time.Hour)) {
		t.Fatal("not there", a.Expires)
	}
	f, _, err := s.Open(b.ID, "gaps")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for _, bad := range [][2]string{{b.ID, "nogaps"}, {b.ID, "../queue.json"}, {b.Key, "gaps"}, {"../../x", "gaps"}, {"", "gaps"}} {
		if _, _, err := s.Open(bad[0], bad[1]); !os.IsNotExist(err) {
			t.Error("opened", bad, err)
		}
	}
	d := made(t, s, "p1", 3, 300) // 1100 > 1000: the oldest goes
	if _, _, ok := s.Get(a.ID); ok {
		t.Error("the oldest is still there")
	}
	if _, err := os.Stat(s.file(&a, "gaps")); !os.IsNotExist(err) {
		t.Error("its file is still there")
	}
	if _, _, ok := s.Get(b.ID); !ok {
		t.Error("a newer one is gone")
	}
	c.t = c.t.Add(72*time.Hour + time.Second)
	cfg.On = false // cleaning goes on while it is off
	s.Clean()
	if es, _ := os.ReadDir(s.Dir); len(es) != 1 {
		t.Error("files after the time:", es)
	}
	if j, _, ok := s.Of(recName, 3); !ok || j.State != Expired || j.ID != d.ID {
		t.Error(j, ok)
	}
	c.t = c.t.Add(keepNote + time.Second)
	s.Clean()
	if len(s.jobs) != 0 {
		t.Error("still remembered:", s.jobs)
	}
}

// Only the store's own files are deleted.
func TestCleanOwnFilesOnly(t *testing.T) {
	s, _, _ := testStore(t)
	j := made(t, s, "p1", 1, 100)
	orphan := "0123456789abcdef-gaps.mp4"
	for _, n := range []string{orphan, orphan + ".part", "notes.txt", "0123456789abcdef-other.mp4", "x.mp4", "0123456789abcdef-gaps.mp4.bak"} {
		if err := os.WriteFile(filepath.Join(s.Dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(s.Dir, "fedcba9876543210-gaps.mp4")); err != nil {
		t.Fatal(err)
	}
	s.Clean()
	es, _ := os.ReadDir(s.Dir)
	var left []string
	for _, e := range es {
		left = append(left, e.Name())
	}
	if len(left) != 7 { // 4 of somebody else, the link, the queue and the video
		t.Error(left)
	}
	if err := os.Remove(s.file(&j, "gaps")); err != nil {
		t.Fatal(err)
	}
	s.Clean()
	if _, _, ok := s.Get(j.ID); ok {
		t.Error("a video without its file")
	}
}

func TestRestart(t *testing.T) {
	s, _, c := testStore(t)
	a := made(t, s, "p1", 1, 100)
	_, _, _ = s.Request("p1", entry(2))
	b, _, _ := s.Of(recName, 2)
	b, _ = s.Take(b.Key, false)
	whole := movie(100)
	if _, err := putPiece(s, b, "gaps", 0, 40, whole); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.file(&b, "gaps")+".part", os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("the server stopped in the middle of the next piece")
	_ = f.Close()
	again := &Store{Dir: s.Dir, Settings: s.Settings, Now: c.now, Free: s.Free}
	again.Clean()
	if _, _, ok := again.Get(a.ID); !ok {
		t.Error("the video is gone")
	}
	if m, ok := again.Making(b.Key); !ok || m.Parts["gaps"].Have != 40 {
		t.Error("the upload is gone:", m)
	}
	if have, err := putPiece(again, b, "gaps", 40, 60, whole); err != nil || have != 100 {
		t.Error("the upload can't go on:", have, err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, queueName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := &Store{Dir: s.Dir, Settings: s.Settings, Now: c.now, Free: s.Free}
	broken.Clean()
	if _, _, err := broken.Request("p1", entry(9)); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, queueName+".bad")); err != nil {
		t.Error(err)
	}
}

func TestNotSaved(t *testing.T) {
	s, _, _ := testStore(t)
	s.Dir = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(s.Dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Request("p1", entry(1)); !errors.Is(err, ErrSave) || len(s.jobs) != 0 {
		t.Error(err, s.jobs)
	}
}

func TestVerifier(t *testing.T) {
	c := &clock{time.Unix(1800000000, 0)}
	v := NewVerifier(c.now)
	c.t = c.t.Add(time.Minute)
	const key, nonce = "0123456789abcdef0123456789abcdef", "00112233445566778899aabbccddeeff"
	hash := sum(nil)
	req := func(change func(h http.Header), method, target, at, nonce string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.Header.Set(HeaderTime, at)
		r.Header.Set(HeaderNonce, nonce)
		r.Header.Set(HeaderBody, hash)
		r.Header.Set(HeaderSignature, SignRequest(key, "POST", "/a?b=c", at, nonce, hash))
		if change != nil {
			change(r.Header)
		}
		return r
	}
	at := func(d time.Duration) string { return strconv.FormatInt(c.t.Add(d).Unix(), 10) }
	for name, r := range map[string]*http.Request{
		"method":       req(nil, "PUT", "/a?b=c", at(0), nonce),
		"path":         req(nil, "POST", "/x?b=c", at(0), nonce),
		"query":        req(nil, "POST", "/a?b=d", at(0), nonce),
		"too old":      req(nil, "POST", "/a?b=c", at(-signWindow-time.Second), nonce),
		"too new":      req(nil, "POST", "/a?b=c", at(signWindow+time.Second), nonce),
		"before start": req(nil, "POST", "/a?b=c", at(-61*time.Second), nonce),
		"short nonce":  req(nil, "POST", "/a?b=c", at(0), "abc"),
		"body":         req(func(h http.Header) { h.Set(HeaderBody, sum([]byte("x"))) }, "POST", "/a?b=c", at(0), nonce),
		"other nonce":  req(func(h http.Header) { h.Set(HeaderNonce, nonce[:30]+"00") }, "POST", "/a?b=c", at(0), nonce),
		"no signature": req(func(h http.Header) { h.Del(HeaderSignature) }, "POST", "/a?b=c", at(0), nonce),
		"no time":      req(func(h http.Header) { h.Del(HeaderTime) }, "POST", "/a?b=c", at(0), nonce),
		"no body hash": req(func(h http.Header) { h.Del(HeaderBody) }, "POST", "/a?b=c", at(0), nonce),
	} {
		if _, _, err := v.Check(key, r); err == nil {
			t.Error("accepted:", name)
		}
	}
	good := func() *http.Request { return req(nil, "POST", "/a?b=c", at(0), nonce) }
	if _, _, err := v.Check("", good()); err == nil {
		t.Error("accepted without a key")
	}
	if n, b, err := v.Check(key, good()); err != nil || n != nonce || b != hash {
		t.Fatal(n, b, err)
	}
	if _, _, err := v.Check(key, good()); err == nil {
		t.Error("the same nonce twice")
	}
	c.t = c.t.Add(signWindow)
	if _, _, err := v.Check(key, req(nil, "POST", "/a?b=c", at(-signWindow), nonce)); err == nil {
		t.Error("the same request at the end of its time")
	}
	c.t = c.t.Add(2 * signWindow)
	if _, _, err := v.Check(key, req(nil, "POST", "/a?b=c", at(0), nonce+"00")); err != nil || len(v.nonces) != 1 {
		t.Error("old nonces are kept:", len(v.nonces), err)
	}
}

func TestGateAndPace(t *testing.T) {
	var g Gate
	a, ok1 := g.Enter("a", 3, 2)
	_, ok2 := g.Enter("a", 3, 2)
	_, ok3 := g.Enter("a", 3, 2)
	_, ok4 := g.Enter("b", 3, 2)
	_, ok5 := g.Enter("c", 3, 2)
	if !ok1 || !ok2 || ok3 || !ok4 || ok5 {
		t.Error(ok1, ok2, ok3, ok4, ok5)
	}
	a()
	a()
	if _, ok := g.Enter("c", 3, 2); !ok || g.all != 3 || g.per["a"] != 1 {
		t.Error("not given back once:", g.all, g.per)
	}
	var p Pace
	start := time.Now()
	for range 12 { // 1200 bytes at 1000 a second: a second's worth at once, then 0.2 s
		if err := p.wait(t.Context(), 100, 1000); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 150*time.Millisecond || d > 2*time.Second {
		t.Error(d)
	}
}

func left(s *Store, who string) int { n, _, _ := s.Left(who); return n }

// All players together get so many a server day; it starts again at the reset (6 AM in New York = 11:00 UTC in winter).
func TestLimitOfAll(t *testing.T) {
	s, cfg, c := testStore(t)
	cfg.PerDay, cfg.MaxWaiting = 2, 9
	c.t = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for i, who := range []string{"p1", "p2"} {
		if _, _, err := s.Request(who, entry(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Request("p3", entry(3)); err != ErrDay {
		t.Error(err)
	}
	if _, _, err := s.Request("p3", entry(1)); err != nil {
		t.Error("a video that is made anyway:", err)
	}
	if own, all, reset := s.Left("p3"); own != 2 || all != 0 || !reset.Equal(time.Date(2026, 12, 28, 11, 0, 0, 0, time.UTC)) {
		t.Error(own, all, reset)
	}
	c.t = c.t.Add(time.Hour)
	if _, _, err := s.Request("p3", entry(3)); err != nil {
		t.Error("after the reset:", err)
	}
	if _, all, _ := s.Left("p3"); all != 1 {
		t.Error("left after the reset:", all)
	}
}

func TestList(t *testing.T) {
	s, cfg, c := testStore(t)
	cfg.PerPlayer = 9
	run := func(all bool) string {
		var b bytes.Buffer
		if err := List(s.Dir, all, c.t.Add(90*time.Minute), &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := run(false); got != "" {
		t.Errorf("no queue: %q", got)
	}
	d := made(t, s, "p1", 1, 100)
	if got := run(false); got != "" {
		t.Errorf("nothing waiting: %q", got)
	}
	e := entry(2)
	e.Names = [2]string{"Evil\nready", "x"}
	_, _, _ = s.Request("person", e)
	_, _, _ = s.Request("person", entry(3))
	j := take(t, s, 2)
	_ = put(s, j, "nogaps", movie(100))
	w, _, _ := s.Of(recName, 3)
	want := j.Key + " rendering " + recName + " battle=2 missing=gaps age=1h30m0s attempts=1\n" + w.Key + " waiting " + recName + " battle=3 missing=nogaps,gaps age=1h30m0s attempts=0\n"
	if got := run(false); got != want {
		t.Errorf("%q\nwant %q", got, want)
	}
	if got := run(true); got != d.Key+" ready "+recName+" battle=1 missing=- age=1h30m0s attempts=1\n"+want {
		t.Errorf("all: %q", got)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, queueName), []byte(`[{"key":"a\nb","state":"waiting","record":"\u001b[2J x"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(false); strings.Count(got, "\n") != 1 || strings.Contains(got, "\x1b") {
		t.Errorf("%q", got)
	}
}
