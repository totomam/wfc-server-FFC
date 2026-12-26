package sake

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A slow client gets a long answer in full, past the server's own write limit; a short answer keeps that limit.
func TestB163LongAnswerToASlowClient(t *testing.T) {
	savedLong := longAnswer
	defer func() { longAnswer = savedLong }()
	payload := bytes.Repeat([]byte("x"), 8<<20) // more than the socket buffers hold
	get := func() int {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeStorageAnswer("test", w, payload) }))
		s.Config.WriteTimeout = 300 * time.Millisecond
		s.Start()
		defer s.Close()
		c, err := net.Dial("tcp", s.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
		time.Sleep(900 * time.Millisecond) // it takes nothing for a while
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		all, _ := io.ReadAll(c)
		return bytes.Count(all, []byte("x")) - bytes.Count(all[:min(len(all), 200)], []byte("text/xml"))
	}
	if n := get(); n < len(payload) {
		t.Errorf("long answer: %d of %d bytes", n, len(payload))
	}
	longAnswer = len(payload) + 1
	if n := get(); n >= len(payload) {
		t.Error("the server's own limit does not cut the answer: this test proves nothing")
	}
}
