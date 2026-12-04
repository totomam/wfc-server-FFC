package nas

import (
	"context"
	"net"
	"net/http"
)

// Server closes first on /ac and /pr (s213 ops item 3, IDEAS.md S3).
//
// The DS's DWC HTTP client makes one connection per request and never reuses it (DWCi_Http_Thread). When the
// DS closes first it writes an SSL close_notify alert and blocks until the server ACKs it, then sends FIN and
// waits again (CPSi_SslShutdown, CPS_TcpClose): about two round trips plus a delayed ACK per request. When the
// server's FIN arrives right behind the response, the DS skips the alert and only waits for the ACK of its own
// FIN: one round trip. So on the DS exploit TLS path the auth answers carry "Connection: close", which makes
// net/http close the connection right after the body. Content-Length stays (the DS ends the body on it).
//
// Other clients keep keep-alive, unless their request itself asked to close (HTTP/1.0 without keep-alive, or
// "Connection: close"); then the header is only echoed (net/http closes those connections anyway).

type nasConnKey struct{}

// nasConnContext stores the accepted connection in each request's context (http.Server.ConnContext).
func nasConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, nasConnKey{}, c)
}

// connIsDSExploitTLS reports whether c is a connection on the DS exploit TLS path (SSLv3 console handshake).
func connIsDSExploitTLS(c net.Conn) bool {
	if in, ok := c.(*nasInConn); ok {
		c = in.Conn
	}
	tc, ok := c.(*tlsConnection)
	if !ok {
		return false
	}
	console, ok := tc.tlsConn.(*consoleTLSConn)
	return ok && console.Version == VersionSSL30
}

// requestIsDSExploitTLS reports whether r arrived on the DS exploit TLS path.
func requestIsDSExploitTLS(r *http.Request) bool {
	c, ok := r.Context().Value(nasConnKey{}).(net.Conn)
	return ok && connIsDSExploitTLS(c)
}

// closeAfterReply marks the response "Connection: close" for DS exploit TLS requests and for requests that asked
// to close themselves. Call before the response header is written.
func closeAfterReply(w http.ResponseWriter, r *http.Request) {
	if r.Close || requestIsDSExploitTLS(r) {
		w.Header().Set("Connection", "close")
	}
}
