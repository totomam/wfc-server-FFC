package nas

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestConnIsDSExploitTLS(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ds := &tlsConnection{Conn: a, handshake: true, tlsConn: &consoleTLSConn{Version: VersionSSL30}}
	wii := &tlsConnection{Conn: a, handshake: true, tlsConn: &consoleTLSConn{Version: VersionTLS10}}
	cases := []struct {
		c    net.Conn
		want bool
	}{
		{&nasInConn{Conn: ds}, true},
		{ds, true},
		{&nasInConn{Conn: wii}, false},
		{&nasInConn{Conn: &tlsConnection{Conn: a}}, false}, // real TLS / no handshake yet
		{&nasInConn{Conn: a}, false},                       // plain HTTP
		{a, false},
	}
	for i, c := range cases {
		if got := connIsDSExploitTLS(c.c); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

// serveOnce runs an http.Server whose ConnContext marks every connection as DS exploit TLS (or not), sends one
// HTTP/1.1 keep-alive request and reports whether the server closed the connection right after the response.
func serveOnce(t *testing.T, ds bool, request string) (closed bool, resp *http.Response) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	fake := net.Conn(&nasInConn{Conn: &tlsConnection{Conn: a}})
	if ds {
		fake = &nasInConn{Conn: &tlsConnection{Conn: a, handshake: true, tlsConn: &consoleTLSConn{Version: VersionSSL30}}}
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			closeAfterReply(w, r)
			body := "returncd=001\x00"
			w.Header().Set("Content-Length", "13")
			_, _ = io.WriteString(w, body)
		}),
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context { return nasConnContext(ctx, fake) },
	}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err = http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 13))
	if string(body) != "returncd=001\x00" {
		t.Fatalf("body %q", body)
	}
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err = br.ReadByte()
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		return false, resp
	}
	return err == io.EOF || (err != nil && strings.Contains(err.Error(), "reset")), resp
}

const keepAliveReq = "POST /ac HTTP/1.1\r\nHost: nas.nintendowifi.net\r\nContent-Length: 0\r\n\r\n"

func TestCloseFirstDS(t *testing.T) {
	closed, resp := serveOnce(t, true, keepAliveReq)
	if !closed || !resp.Close {
		t.Fatalf("DS request: closed=%v Connection: close=%v, want the server to close right after the response", closed, resp.Close)
	}
	if resp.ContentLength != 13 {
		t.Fatal("Content-Length must stay on the DS answer")
	}
}

func TestCloseFirstKeepsKeepAliveForOthers(t *testing.T) {
	closed, resp := serveOnce(t, false, keepAliveReq)
	if closed || resp.Close {
		t.Fatalf("non-DS HTTP/1.1 request: closed=%v Connection: close=%v, want keep-alive", closed, resp.Close)
	}
}

func TestCloseFirstHonoursRequestClose(t *testing.T) {
	for _, req := range []string{
		"POST /ac HTTP/1.0\r\nHost: nas.nintendowifi.net\r\nContent-Length: 0\r\n\r\n",
		"POST /ac HTTP/1.1\r\nHost: nas.nintendowifi.net\r\nConnection: close\r\nContent-Length: 0\r\n\r\n",
	} {
		closed, resp := serveOnce(t, false, req)
		if !closed || !resp.Close {
			t.Fatalf("%q: closed=%v Connection: close=%v", strings.SplitN(req, "\r\n", 2)[0], closed, resp.Close)
		}
	}
}
