//go:build linux

package nas

import (
	"net"

	"golang.org/x/sys/unix"
)

// unackedBytes is how much of what was sent the other side has not acknowledged (SIOCOUTQ), without the close itself, which the
// kernel counts as one byte. -1 = unknown.
func unackedBytes(tcp *net.TCPConn) int {
	raw, err := tcp.SyscallConn()
	if err != nil {
		return -1
	}
	n := -1
	if cerr := raw.Control(func(fd uintptr) { n, err = unix.IoctlGetInt(int(fd), unix.SIOCOUTQ) }); cerr != nil || err != nil {
		return -1
	}
	return max(n-1, 0)
}
