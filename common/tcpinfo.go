package common

import (
	"errors"
	"time"
	"wwfc/logging"
)

// TCPRTTInfo is the kernel's view of one TCP connection's round trip (Linux TCP_INFO; zero elsewhere).
type TCPRTTInfo struct {
	OK     bool          // false: not available on this OS / connection type
	RTT    time.Duration // smoothed RTT (srtt)
	RTTVar time.Duration // RTT variance
	MinRTT time.Duration // lowest RTT seen on the connection
}

// ConnRTT asks the frontend for the kernel RTT of one of its connections (backend side). An older frontend
// without the RPC method answers an error; callers only log.
func ConnRTT(server string, index uint64) (TCPRTTInfo, error) {
	if rpcFrontend == nil {
		ConnectFrontend()
	}
	var info TCPRTTInfo
	err := rpcFrontend.Call("RPCFrontendPacket.ConnRTT", RPCFrontendPacket{Server: server, Index: index}, &info)
	return info, err
}

// LogConnRTT logs a connection's kernel RTT once (s213 ops item 5: once per GPCM login). Silent when the OS has
// no TCP_INFO; a failure is a debug line only.
func LogConnRTT(moduleName string, server string, index uint64) {
	info, err := ConnRTT(server, index)
	if err != nil {
		logging.Debug(moduleName, "TCP RTT unavailable:", err)
		return
	}
	if !info.OK {
		return
	}
	logging.Info(moduleName, "TCP RTT", info.RTT.Round(100*time.Microsecond).String(), "var", info.RTTVar.Round(100*time.Microsecond).String(),
		"min", info.MinRTT.Round(100*time.Microsecond).String())
}

// ErrNoTCPInfo: the connection is not a TCP socket.
var ErrNoTCPInfo = errors.New("not a TCP connection")
