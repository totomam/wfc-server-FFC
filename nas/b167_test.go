package nas

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wwfc/ffclimit"
)

func TestB167HeaderSize(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := newNASServer("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	go func() { _ = s.Serve(&httpListener{Listener: l}) }()
	defer s.Close()
	for lines, want := range map[int]string{20: "204", 10000: "431"} {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		b.WriteString("GET / HTTP/1.1\r\nHost: x\r\n")
		for i := range lines {
			fmt.Fprintf(&b, "a%d:\r\n", i)
		}
		b.WriteString("Connection: close\r\n\r\n")
		go func() { _, _ = io.WriteString(c, b.String()) }()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		out, _ := io.ReadAll(c)
		_ = c.Close()
		if !bytes.HasPrefix(out, []byte("HTTP/1.1 "+want)) {
			t.Errorf("%d lines: %.40q", lines, out)
		}
	}
}

// The game's host names have the game's limit for every path.
func TestB167LimitForEveryPath(t *testing.T) {
	ffclimit.Reset()
	defer ffclimit.Reset()
	for path, limited := range map[string]bool{"/api/x": true, "/x": true} {
		ffclimit.Reset()
		n := 0
		for range 300 {
			r := httptest.NewRequest("GET", "http://gamestats.gs.nintendowifi.net"+path, nil)
			w := httptest.NewRecorder()
			handleRequest(w, r)
			if w.Code == 503 {
				n++
			}
		}
		if (n > 0) != limited {
			t.Errorf("%s: %d refused", path, n)
		}
	}
}

// One address cannot push out the sessions of the others.
func TestB167SessionsPerAddress(t *testing.T) {
	c := newDSSessionCache(dsSessionMax, time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	first, _ := newDSSessionID()
	c.put("198.51.100.1", first, make([]byte, 48), VersionSSL30, dsCipherRC4MD5)
	for range 2 * dsSessionMax {
		now = now.Add(time.Millisecond)
		id, _ := newDSSessionID()
		c.put(dsClientIP("NAS-TLS:198.51.100.2:1234"), id, make([]byte, 48), VersionSSL30, dsCipherRC4MD5)
	}
	if _, _, ok := c.get(first[:], VersionSSL30, []uint16{dsCipherRC4MD5}); !ok || c.len() != 1+dsSessionMaxPerIP {
		t.Errorf("kept %v, %d sessions", ok, c.len())
	}
}
