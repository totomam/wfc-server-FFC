package natneg

import (
	"encoding/binary"
	"net"
	"time"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// CONNECT resends until the client's CONNECT_ACK arrives: the first connectFastTries rounds connectResend apart
// (200 ms: a lost CONNECT costs the pair little), then connectSlowResend apart, and at most connectMaxTries
// rounds in all (25 rounds = about 9.5 s). Before the cap an unacked pair got a CONNECT every 200 ms until the
// 30 s session TTL (~150 rounds), so spoofed INITs could make the server send ~140x their bytes.
var (
	connectResend     = 200 * time.Millisecond
	connectSlowResend = 500 * time.Millisecond
	connectFastTries  = 10
	connectMaxTries   = 25
)

func (session *NATNEGSession) sendConnectRequests(moduleName string) {
	for id, sender := range session.Clients {
		if !sender.isMapped() || sender.ConnectingIndex != id {
			continue
		}

		for destID, destination := range session.Clients {
			if id == destID || !destination.isMapped() || destination.ConnectingIndex != destID {
				continue
			}

			if _, hasResult := destination.Result[id]; hasResult {
				continue
			}

			logging.Notice(moduleName, "Exchange connect requests between", aurora.BrightCyan(id), "and", aurora.BrightCyan(destID))
			sender.ConnectingIndex = destID
			sender.ConnectAck = false
			destination.ConnectingIndex = id
			destination.ConnectAck = false

			// Same-home pair (same_home.go): with natneg_same_home_local, the first attempt for a pair of
			// profiles sends each console the other's local address; every other case sends the public one.
			att := session.decideSameHome(moduleName, sender, destination)
			useLocal := att != nil && att.useLocal

			fast, slow, fastTries, maxTries := connectResend, connectSlowResend, connectFastTries, connectMaxTries
			go func(session *NATNEGSession, sender *NATNEGClient, destination *NATNEGClient) {
				for try := 1; try <= maxTries; try++ {
					mutex.RLock()
					open := session.Open
					mutex.RUnlock()
					if !open {
						return
					}

					// The packet handlers change ConnectAck / ConnectingIndex under session.mutex.
					session.mutex.RLock()
					check := false

					if !destination.ConnectAck && destination.ConnectingIndex == sender.Index {
						check = true
						sender.sendConnectRequestPacket(natnegConn, destination, session.Version, useLocal)
					}

					if !sender.ConnectAck && sender.ConnectingIndex == destination.Index {
						check = true
						destination.sendConnectRequestPacket(natnegConn, sender, session.Version, useLocal)
					}

					session.mutex.RUnlock()

					if !check {
						return
					}

					if try < fastTries {
						time.Sleep(fast)
					} else {
						time.Sleep(slow)
					}
				}
			}(session, sender, destination)
		}
	}
}

// sendConnectRequestPacket tells destination where to reach client: client's public address, or with useLocal
// (same-home pair, same_home.go) the private address client reported in its INIT.
func (client *NATNEGClient) sendConnectRequestPacket(conn net.PacketConn, destination *NATNEGClient, version byte, useLocal bool) {
	peerAddr := client.ServerIP
	if useLocal {
		peerAddr = client.LocalIP
	}
	connectHeader := createPacketHeader(version, NNConnectRequest, destination.Cookie)
	connectHeader = append(connectHeader, common.IPFormatBytes(peerAddr)...)
	_, port := common.IPFormatToInt(peerAddr)
	connectHeader = binary.BigEndian.AppendUint16(connectHeader, port)
	// Two bytes: "gotyourdata" and "finished"
	connectHeader = append(connectHeader, 0x42, 0x00)

	destIPAddr, err := net.ResolveUDPAddr("udp", destination.NegotiateIP)
	common.ShouldNotError(err)
	_, _ = conn.WriteTo(connectHeader, destIPAddr)
}

func (session *NATNEGSession) handleConnectReply(conn net.PacketConn, addr net.Addr, buffer []byte, moduleName string, version byte) {
	common.MaybeUnused(conn, addr, buffer, moduleName, version)

	if len(buffer) < 2 {
		logging.Error(moduleName, "Invalid packet size")
		return
	}

	// portType := buffer[0]
	clientIndex := buffer[1]
	// useGamePort := buffer[2]
	// localIPBytes := buffer[3:7]

	if client, exists := session.Clients[clientIndex]; exists {
		client.ConnectAck = true
	}
}
