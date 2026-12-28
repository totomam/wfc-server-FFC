package nas

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"

	"wwfc/api"
	"wwfc/replayvideo"
)

// A piece of a video is larger than any other request. It passes the real listener and limits, also when it takes longer than the
// server's usual time for a request.
func TestVideoPieceThroughTheServer(t *testing.T) {
	s := replayvideo.Videos
	dir, settings, savedRead := s.Dir, s.Settings, nasReadTimeout
	nasReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { s.Dir, s.Settings, nasReadTimeout = dir, settings, savedRead })
	s.Dir = t.TempDir()
	s.Settings = func() replayvideo.Settings {
		return replayvideo.Settings{On: true, Keep: time.Hour, MaxBytes: 1 << 30, FileBytes: 1 << 30, PerDay: 9, PerPlayer: 9, MaxWaiting: 9, Lease: time.Hour,
			Downloads: 2, DownsEach: 2, BytesPerSec: 1 << 30}
	}
	j, _, err := s.Request("p", replayvideo.Entry{Record: "r", Battle: 1})
	if err != nil {
		t.Fatal(err)
	}
	if j, err = s.Take(j.Key, false); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(api.VideoUploadPath, api.HandleFFCVideoUpload)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultServeMux
	http.DefaultServeMux = mux
	srv := newNASServer("", http.HandlerFunc(handleRequest))
	go func() { _ = srv.Serve(&httpListener{Listener: limitConns(l)}) }()
	t.Cleanup(func() { _ = srv.Close(); http.DefaultServeMux = old })

	box := func(kind string, n int) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(n+8)), append([]byte(kind), make([]byte, n)...)...)
	}
	movie := append(append(box("ftyp", 8), box("moov", 8)...), box("mdat", replayvideo.PieceMax)...)
	hash := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	put := func(n, from, to int) (int, string) {
		b := movie[from:to]
		target := fmt.Sprintf("%s%s/gaps?at=%d&size=%d&sha256=%s", api.VideoUploadPath, j.Key, from, len(movie), hash(movie))
		// the first half, a pause, the rest
		body := io.MultiReader(bytes.NewReader(b[:len(b)/2]), pause{}, bytes.NewReader(b[len(b)/2:]))
		r, _ := http.NewRequest("PUT", "http://"+l.Addr().String()+target, body)
		r.ContentLength = int64(len(b))
		at, nonce := strconv.FormatInt(time.Now().Unix(), 10), fmt.Sprintf("%032x", n)
		r.Header.Set(replayvideo.HeaderTime, at)
		r.Header.Set(replayvideo.HeaderNonce, nonce)
		r.Header.Set(replayvideo.HeaderBody, hash(b))
		r.Header.Set(replayvideo.HeaderSignature, replayvideo.SignRequest(j.Code, "PUT", target, at, nonce, hash(b)))
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
	if code, out := put(1, 0, replayvideo.PieceMax); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := put(2, replayvideo.PieceMax, len(movie)); code != 200 || out != fmt.Sprintf(`{"complete":true,"have":%d}`, len(movie)) {
		t.Fatal(code, out)
	}
}

type pause struct{}

func (pause) Read([]byte) (int, error) { time.Sleep(600 * time.Millisecond); return 0, io.EOF }
