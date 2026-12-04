//go:build !linux

package common

import "net"

// TCPRTT is a no-op outside Linux (no TCP_INFO): OK = false.
func TCPRTT(c net.Conn) (TCPRTTInfo, error) {
	return TCPRTTInfo{}, nil
}
