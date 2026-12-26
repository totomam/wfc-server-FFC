package natneg

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/qr2"
	"wwfc/relay"

	"github.com/logrusorgru/aurora/v3"
)

func (session *NATNEGSession) handleReport(conn net.PacketConn, addr net.Addr, buffer []byte, _moduleName string, version byte) {
	// The reply echoes the first 9 bytes of the report.
	if len(buffer) < 9 {
		logging.Error(_moduleName, "Invalid packet size")
		return
	}

	response := createPacketHeader(version, NNReportReply, session.Cookie)
	response = append(response, buffer[:9]...)
	response[14] = 0
	_, _ = conn.WriteTo(response, addr)

	// portType := buffer[0]
	clientIndex := buffer[1]
	result := buffer[2]
	// natType := buffer[3]
	// mappingScheme := buffer[7]
	// gameName, err := common.GetString(buffer[11:])

	moduleName := "NATNEG:" + fmt.Sprintf("%08x/", session.Cookie) + addr.String()
	logging.Notice(moduleName, "Report from", aurora.BrightCyan(clientIndex), "result:", aurora.Cyan(result))

	if client, exists := session.Clients[clientIndex]; exists {
		if hostIP(addr.String()) != nil && hostIP(client.ServerIP) != nil && !hostIP(addr.String()).Equal(hostIP(client.ServerIP)) {
			logging.Error(moduleName, "Report for client", aurora.BrightCyan(clientIndex), "from another address; ignored") // batch 169
			return
		}
		// ConnectingIndex == own index means no CONNECT was ever sent to this client (init.go starts it there):
		// the report would record a "result" against itself and feed qr2 the client's own address twice.
		if client.ConnectingIndex == clientIndex {
			logging.Error(moduleName, "Client", aurora.BrightCyan(clientIndex), "reported result with no connection attempt")
			return
		}
		connecting, connExists := session.Clients[client.ConnectingIndex]
		if !connExists || connecting == nil {
			logging.Error(moduleName, "Report for unknown connecting index", aurora.Cyan(client.ConnectingIndex))
			return
		}
		client.Result[client.ConnectingIndex] = result
		botReport(session.Cookie, result) // batch 83
		// Batch 79: a relayed attempt that failed sends this pair's retry direct, as soon as the first console
		// reports it (relay.MarkDirect; cross-region pairs are never sent direct, see relayEndpointFor).
		if session.RelayEndpoint != "" && result != 1 {
			markRelayFailed(session.Cookie, client.ServerIP, connecting.ServerIP)
		}
		client.ConnectingIndex = clientIndex
		client.ConnectAck = false

		if otherResult, hasResult := connecting.Result[clientIndex]; hasResult {
			if otherResult != 1 {
				result = otherResult
			}
			session.logSameHomeOutcome(moduleName, clientIndex, connecting.Index, result)
			// FFC battle record (ffcplay): the pair's NATNEG outcome.
			if pidA, pidB := client.profile(), connecting.profile(); pidA != "" && pidB != "" {
				natnegResult(session.Cookie, pidA, pidB, result)
			}
			if !isValidIPv4Port(client.ServerIP) || !isValidIPv4Port(connecting.ServerIP) {
				logging.Error(moduleName, "Report with invalid server IP", aurora.Cyan(client.ServerIP), aurora.Cyan(connecting.ServerIP))
			} else {
				qr2.ProcessNATNEGReport(result, client.ServerIP, connecting.ServerIP)
			}
		}
	}

	// Send remaining requests
	session.sendConnectRequests(moduleName)
}

// profileIDByAddr and natnegResult are qr2's and ffcplay's (tests replace them).
var (
	profileIDByAddr = qr2.ProfileIDByAddr
	natnegResult    = ffcplay.NatnegResultAddr
)

// profile is the client's profile id: the one it registered with, else the one at its address now.
func (client *NATNEGClient) profile() string {
	if client.ProfileID != "" {
		return client.ProfileID
	}
	pid, _ := profileIDByAddr(client.ServerIP)
	return pid
}

// isValidIPv4Port reports whether s is "a.b.c.d:port", the only form
// common.IPFormatToInt accepts without panicking.
func isValidIPv4Port(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(host); ip == nil || ip.To4() == nil || strings.Contains(host, ":") {
		return false
	}
	p, err := strconv.Atoi(port)
	return err == nil && p >= 0 && p <= 0xffff
}

// markRelayFailed resolves the two consoles' profiles and marks the pair to go direct next time (batch 79),
// as far as relay_fallback allows it (batch 92).
func markRelayFailed(cookie uint32, addrA, addrB string) {
	pa, okA := qr2.ProfileIDByAddr(addrA)
	pb, okB := qr2.ProfileIDByAddr(addrB)
	if !okA || !okB {
		return
	}
	a, errA := strconv.ParseUint(pa, 10, 32)
	b, errB := strconv.ParseUint(pb, 10, 32)
	if errA == nil && errB == nil {
		relay.ReportFailed(cookie, uint32(a), uint32(b), "natneg reported a failed relayed connection")
	}
}
