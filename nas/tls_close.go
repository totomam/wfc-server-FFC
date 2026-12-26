package nas

import (
	"errors"
	"io"
	"net"
	"syscall"
	"time"
	"wwfc/logging"
)

// Batch 147: did an answer reach the console? After an answer over the console TLS path the server closes its own direction and
// waits for the console to close the other one. The DS answers our FIN at once, and only after it has taken all data, so its close
// shows that its network code has the whole answer (not that the game liked it). Late bytes from the console are read and
// dropped, so they can't turn the close into a reset. Nothing waits for this: it runs on its own, keeps the connection's
// slot (connlimit) for at most consoleCloseWait, and a shutdown doesn't stop for it.
var consoleCloseWait = 3 * time.Second

// tcpOf finds the TCP connection under the connection limit's wrapper; nil when there is none.
func tcpOf(c net.Conn) *net.TCPConn {
	for {
		switch v := c.(type) {
		case *net.TCPConn:
			return v
		case interface{ NetConn() net.Conn }:
			c = v.NetConn()
		default:
			return nil
		}
	}
}

func closeAnswered(moduleName string, conn net.Conn, tcp *net.TCPConn, written int64) {
	defer func() { _ = conn.Close() }()
	// Batch 164: the timer holds the limit also when the web server's own cleanup takes the deadline away (after a failed write).
	limit := time.AfterFunc(consoleCloseWait+100*time.Millisecond, func() { _ = conn.Close() })
	defer limit.Stop()
	start := time.Now()
	err := tcp.CloseWrite()
	if err == nil {
		_ = tcp.SetDeadline(start.Add(consoleCloseWait))
		buf := make([]byte, 512)
		for err == nil {
			_, err = tcp.Read(buf)
		}
	}
	took := time.Since(start).Round(time.Millisecond).String()
	if errors.Is(err, io.EOF) {
		logging.Info(moduleName, "Answer delivered:", written, "bytes, closed by the console after", took)
		return
	}
	why := "no close within " + consoleCloseWait.String()
	switch {
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ENOTCONN), errors.Is(err, syscall.EPIPE):
		why = "reset by the console"
	case !isTimeout(err) && !errors.Is(err, net.ErrClosed):
		why = err.Error()
	}
	logging.Notice(moduleName, "Answer not confirmed:", written, "bytes,", why+",", unackedBytes(tcp), "bytes unacknowledged after", took)
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
