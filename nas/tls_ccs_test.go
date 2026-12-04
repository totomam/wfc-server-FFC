package nas

import (
	"bytes"
	"net"
	"sync"
	"testing"
	"time"
)

type writeRecorder struct {
	net.Conn
	mu     sync.Mutex
	writes [][]byte
}

func (w *writeRecorder) Write(b []byte) (int, error) {
	w.mu.Lock()
	w.writes = append(w.writes, bytes.Clone(b))
	w.mu.Unlock()
	return w.Conn.Write(b)
}

// The full DS handshake sends ChangeCipherSpec and the server Finished in a single write.
func TestDSFullHandshakeCCSAndFinishedOneWrite(t *testing.T) {
	c := setupDSTest(t)
	cli, srv := net.Pipe()
	rec := &writeRecorder{Conn: srv}
	done := make(chan error, 1)
	go func() {
		sc := &tlsConnection{Conn: rec}
		buf := make([]byte, 256)
		n, err := sc.Read(buf)
		if err == nil {
			_, err = sc.Write(buf[:n])
		}
		done <- err
		srv.Close()
	}()
	_ = cli.SetDeadline(time.Now().Add(20 * time.Second))
	res, err := c.handshake(cli)
	if err != nil {
		t.Fatal(err)
	}
	res.echo(t, "POST /ac HTTP/1.1")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	cli.Close()

	rec.mu.Lock()
	defer rec.mu.Unlock()
	ccs := []byte{0x14, 0x03, 0x00, 0x00, 0x01, 0x01}
	found := false
	for _, w := range rec.writes {
		if bytes.HasPrefix(w, ccs) {
			if len(w) != len(ccs)+5+0x28+16 || w[len(ccs)] != 0x16 {
				t.Fatalf("CCS write is %d bytes, want CCS + Finished record (%d)", len(w), len(ccs)+5+0x28+16)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("no ChangeCipherSpec write")
	}
}
