package nas

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// oneConn is a listener with a single connection.
type oneConn struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
}

func (l *oneConn) Accept() (c net.Conn, err error) {
	l.once.Do(func() { c = l.conn })
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.conn.LocalAddr() }

// Answers of every length reach a console complete through the web server and its encryption, in records it can take.
func TestLongAnswersOverConsoleTLS(t *testing.T) {
	c := setupDSTest(t)
	for _, size := range []int{0, 1, 2047, 2049, 4095, 4096, 4097, 6363, 47213, 200000} {
		want := bytes.Repeat([]byte("0123456789abcdefghijklmnopqrstuvwxyz\n"), size/37+1)[:size]
		cli, srv := net.Pipe()
		_ = cli.SetDeadline(time.Now().Add(20 * time.Second))
		l := &oneConn{conn: &tlsConnection{Conn: srv}, done: make(chan struct{})}
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(size))
			if n, err := w.Write(want); n != size || err != nil {
				t.Errorf("%d bytes: wrote %d, %v", size, n, err)
			}
		})}
		go func() { _ = server.Serve(l) }()

		res, err := c.handshake(cli)
		if err != nil {
			t.Fatal(err)
		}
		ask := []byte("POST /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 0\r\n\r\n")
		rec, _ := encryptTLS(res.cmac, res.cw, ask, 1, []byte{0x17, 0x03, 0x00, 0, byte(len(ask))})
		if _, err := cli.Write(rec); err != nil {
			t.Fatal(err)
		}
		var plain bytes.Buffer
		for seq := uint64(1); ; seq++ {
			r, err := readRecord(cli)
			if err != nil {
				break // the server closed the connection
			}
			b := r[5:]
			if len(b) < 17 || len(b) > consoleRecordMax+16 {
				t.Fatalf("%d bytes: a record of %d", size, len(b))
			}
			res.cr.XORKeyStream(b, b)
			n := len(b) - 16
			head := []byte{r[0], r[1], r[2], byte(n >> 8), byte(n)}
			if mac := res.smac.MAC(nil, binary.BigEndian.AppendUint64(nil, seq), head, b[:n], nil); !bytes.Equal(mac, b[n:]) {
				t.Fatalf("%d bytes: record %d has a wrong MAC", size, seq)
			}
			plain.Write(b[:n])
		}
		answer, err := http.ReadResponse(bufio.NewReader(&plain), nil)
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		if got, err := io.ReadAll(answer.Body); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d bytes: %d arrived, %v", size, len(got), err)
		}
		close(l.done)
		_ = server.Close()
		_ = cli.Close()
	}
}

// Write counts the caller's bytes, and stops at the first error.
func TestConsoleWriteCount(t *testing.T) {
	c := setupDSTest(t)
	if res, err := dsConnect(t, c); err != nil || res == nil {
		t.Fatal(err)
	}
	mac, cipher, _, _ := dsCiphers(make([]byte, 48), make([]byte, 32), make([]byte, 32))
	w := &limitedConn{rtPipeConn: rtPipeConn{r: strings.NewReader("")}, left: 2}
	conn := &consoleTLSConn{Conn: w, MacFn: mac, Cipher: cipher}
	if n, err := conn.Write(make([]byte, 5000)); n != 5000 || err != nil || w.left != 0 {
		t.Errorf("wrote %d, %v", n, err)
	}
	w.left = 1
	if n, err := conn.Write(make([]byte, 5000)); n != consoleRecordMax || err == nil {
		t.Errorf("with a closed connection: wrote %d, %v", n, err)
	}
}

// limitedConn takes a number of writes, then fails.
type limitedConn struct {
	rtPipeConn
	left int
}

func (c *limitedConn) Write(b []byte) (int, error) {
	if c.left == 0 {
		return 0, net.ErrClosed
	}
	c.left--
	return len(b), nil
}
