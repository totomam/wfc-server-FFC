//go:build !linux

package nas

import "net"

func unackedBytes(*net.TCPConn) int { return -1 }
