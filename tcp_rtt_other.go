//go:build !linux

package main

import (
	"net"
	"time"
)

func tcpRTT(conn net.Conn) (srtt, rttvar time.Duration, ok bool) { return 0, 0, false }
