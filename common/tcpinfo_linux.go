//go:build linux

package common

import (
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// TCPRTT reads the kernel's smoothed RTT of a TCP connection (TCP_INFO).
func TCPRTT(c net.Conn) (TCPRTTInfo, error) {
	sc, ok := c.(syscall.Conn)
	if !ok {
		return TCPRTTInfo{}, ErrNoTCPInfo
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return TCPRTTInfo{}, err
	}
	var ti *unix.TCPInfo
	var serr error
	if err := raw.Control(func(fd uintptr) {
		ti, serr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
	}); err != nil {
		return TCPRTTInfo{}, err
	}
	if serr != nil {
		return TCPRTTInfo{}, serr
	}
	return TCPRTTInfo{
		OK:     true,
		RTT:    time.Duration(ti.Rtt) * time.Microsecond,
		RTTVar: time.Duration(ti.Rttvar) * time.Microsecond,
		MinRTT: time.Duration(ti.Min_rtt) * time.Microsecond,
	}, nil
}
