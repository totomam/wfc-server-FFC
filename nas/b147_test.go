package nas

import (
	"bytes"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"wwfc/connlimit"
	"wwfc/logging"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Real TCP, the real listener chain (connection limit, TLS, duplicate Host filter) and the real web server.
func TestAnswerDelivery(t *testing.T) {
	c := setupDSTest(t)
	oldWait := consoleCloseWait
	consoleCloseWait = 400 * time.Millisecond
	defer func() { consoleCloseWait = oldWait }()
	out := &syncBuffer{}
	logging.SetLevel(4)
	log.SetOutput(out)
	defer func() { log.SetOutput(os.Stderr); logging.SetLevel(0) }()

	const size = 6363
	base, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	limit := connlimit.NewListener(base, 8, 8)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, _ = w.Write(make([]byte, size))
	})}
	go func() { _ = srv.Serve(&tlsListener{Listener: limit}) }()
	defer srv.Close()

	ask := func() *net.TCPConn {
		t.Helper()
		conn, err := net.Dial("tcp4", base.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		res, err := c.handshake(conn)
		if err != nil {
			t.Fatal(err)
		}
		req := []byte("POST /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		rec, _ := encryptTLS(res.cmac, res.cw, req, 1, []byte{0x17, 0x03, 0x00, 0, byte(len(req))})
		if _, err := conn.Write(rec); err != nil {
			t.Fatal(err)
		}
		return conn.(*net.TCPConn)
	}
	readAll := func(conn net.Conn) (n int) {
		for {
			r, err := readRecord(conn)
			if err != nil {
				return n
			}
			n += len(r) - 5 - 16
		}
	}
	// wait until the log has a new line with want, and the connection's slot is free again
	seen := 0
	expect := func(name, want string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if s := out.String()[seen:]; strings.Contains(s, want) && limit.Active() == 0 {
				if strings.Count(s, "Answer ") != 1 {
					t.Fatalf("%s: %q", name, s)
				}
				seen += len(s)
				return
			}
		}
		t.Fatalf("%s: no %q (%d open) in %q", name, want, limit.Active(), out.String()[seen:])
	}

	conn := ask()
	if n := readAll(conn); n < size {
		t.Fatalf("read %d", n)
	}
	conn.Close()
	expect("normal", "Answer delivered:")

	conn = ask() // bytes that come after our close must not reset the connection
	time.Sleep(100 * time.Millisecond)
	if _, err := conn.Write([]byte("\r\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := readAll(conn); n < size {
		t.Fatalf("late bytes: only %d read", n)
	}
	conn.Close()
	expect("late bytes", "Answer delivered:")

	conn = ask() // takes the answer but never closes
	readAll(conn)
	expect("never closes", "no close from the console, 0 bytes unacknowledged")
	conn.Close()

	conn = ask() // gone with a reset
	time.Sleep(50 * time.Millisecond)
	_ = conn.SetLinger(0)
	conn.Close()
	expect("gone", "reset by the console")
}
