package natneg

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"wwfc/common"
	"wwfc/ffclimit"
	"wwfc/ffcmatch"
	"wwfc/logging"
	"wwfc/qr2"
	"wwfc/relay"

	"github.com/logrusorgru/aurora/v3"
)

const (
	NNInitRequest         = 0x00
	NNInitReply           = 0x01
	NNErtTestRequest      = 0x02
	NNErtTestReply        = 0x03
	NNStateUpdate         = 0x04
	NNConnectRequest      = 0x05
	NNConnectReply        = 0x06
	NNConnectPing         = 0x07
	NNBackupTestRequest   = 0x08
	NNBackupTestReply     = 0x09
	NNAddressCheckRequest = 0x0A
	NNAddressCheckReply   = 0x0B
	NNNatifyRequest       = 0x0C
	NNReportRequest       = 0x0D
	NNReportReply         = 0x0E
	NNPreInitRequest      = 0x0F
	NNPreInitReply        = 0x10

	// Port type
	PortTypeGamePort = 0x00
	PortTypeNATNEG1  = 0x01
	PortTypeNATNEG2  = 0x02
	PortTypeNATNEG3  = 0x03

	// NAT type
	NATTypeNoNat              = 0x00
	NATTypeFirewallOnly       = 0x01
	NATTypeFullCone           = 0x02
	NATTypeRestrictedCone     = 0x03
	NATTypePortRestrictedCone = 0x04
	NATTypeSymmetric          = 0x05
	NATTypeUnknown            = 0x06

	// NAT mapping scheme
	NATMappingUnknown           = 0x00
	NATMappingSamePrivatePublic = 0x01
	NATMappingConsistent        = 0x02
	NATMappingIncremental       = 0x03
	NATMappingMixed             = 0x04
)

type NATNEGSession struct {
	Open    bool
	Version byte
	Cookie  uint32
	mutex   sync.RWMutex
	Clients map[byte]*NATNEGClient

	// Guards against arming more than one cookie-push fallback timer (see
	// fallback.go) per session - repeated PREINIT retransmits shouldn't
	// stack up duplicate timers. Not persisted across a reload; that's fine,
	// a freshly loaded session is allowed to arm it again.
	fallbackScheduled bool

	// Same-home decisions per pair of client indexes (same_home.go), read back when the pair reports. Not
	// persisted across a reload (unexported, so gob skips it): a reloaded session just logs no outcome.
	sameHome map[[2]byte]*sameHomeAttempt

	// Speed-up detection (preinit.go): lastPreinit is each client index's previous NN_PREINIT time, kept only to
	// measure the gap to its next one. speedupFlagged is a one-shot guard, like fallbackScheduled: at most one
	// log line per session even if the fast cadence continues. Neither is persisted across a reload; a reloaded
	// session simply measures its next gap fresh.
	lastPreinit    map[byte]time.Time
	speedupFlagged bool

	// RelayEndpoint (batch 68): set once, to the cross-region relay's public address, when this session's
	// pair is a different-region FFC match and the relay is on (connect.go relayEndpointFor). Non-empty makes
	// sendConnectRequestPacket hand both consoles the relay's address instead of each other's. Empty for every
	// normal (same-region or relay-off) session, so behaviour is unchanged when the feature is off. FFC
	// battles are 1v1, so there is only ever one pair per session.
	RelayEndpoint string
}

type NATNEGClient struct {
	Cookie          uint32
	Index           byte
	ConnectingIndex byte
	ConnectAck      bool
	Result          map[byte]byte
	NegotiateIP     string
	LocalIP         string
	ServerIP        string
	GameName        string
	ProfileID       string // its QR2 profile when it registered: a failed console is often gone when its report is read
}

var (
	sessions   = map[uint32]*NATNEGSession{}
	mutex      = sync.RWMutex{}
	natnegConn net.PacketConn

	inShutdown atomic.Bool
	waitGroup  = sync.WaitGroup{}
)

func StartServer(reload bool) {
	// Get config
	config := common.GetConfig()

	address := *config.GameSpyAddress + ":27901"
	// Code audit of release 2dcfbc3, tier 1 item 3 (same reasoning as qr2.StartServer): "udp4", not "udp" - a
	// dual-stack socket could accept a UDP datagram from a real IPv6 peer, and this package's own
	// common.IPFormatToInt callers (natneg/report.go, natneg/connect.go) panic on anything but "a.b.c.d:port".
	conn, err := net.ListenPacket("udp4", address)
	if err != nil {
		panic(err)
	}

	natnegConn = conn
	inShutdown.Store(false)

	// Cross-region relay (batch 68): start the GT2 relay endpoint whenever both addresses are configured —
	// independent of relay_cross_region, so that flag stays a LIVE on/off switch (re-read every ~5s by
	// relayEndpointFor) for engagement, flippable with no restart. With the flag off the relay just listens
	// and engages nothing; with both addresses unset it never starts and every relay path is a no-op.
	if fc := ffcmatch.GetConfig(); fc.RelayListenAddr != "" && fc.RelayPublicEndpoint != "" {
		if err := relay.Start(fc.RelayListenAddr, fc.RelayPublicEndpoint); err != nil {
			logging.Error("NATNEG", "cross-region relay failed to start:", aurora.BrightRed(err.Error()))
		} else {
			relay.StartPruning()
			logging.Notice("NATNEG", "cross-region relay listening, peer endpoint", aurora.BrightCyan(fc.RelayPublicEndpoint))
		}
	}

	if reload {
		// Load state
		file, err := os.Open("state/natneg_sessions.gob")
		if err != nil {
			panic(err)
		}
		defer func() {
			common.ShouldNotError(file.Close())
		}()

		decoder := gob.NewDecoder(file)
		common.ShouldNotError(decoder.Decode(&sessions))

		for _, session := range sessions {
			cur := session
			time.AfterFunc(30*time.Second, func() {
				closeSession("NATNEG:"+fmt.Sprintf("%08x", cur.Cookie), cur)
			})
		}

		logging.Notice("NATNEG", "Loaded", aurora.Cyan(len(sessions)), "sessions")
	}

	waitGroup.Add(1)

	go func() {
		defer waitGroup.Done()

		// Close the listener when the application closes.
		defer func() {
			_ = conn.Close()
		}()
		logging.Notice("NATNEG", "Listening on", aurora.BrightCyan(address))

		for {
			if inShutdown.Load() {
				return
			}

			buffer := make([]byte, 1024)
			size, addr, err := conn.ReadFrom(buffer)
			if err != nil {
				continue
			}
			if !ffclimit.Allow(ffclimit.NATNEG, ffclimit.IPOf(addr.String())) {
				continue
			}

			waitGroup.Add(1)

			go handleConnection(conn, addr, buffer[:size])
		}
	}()
}

func Shutdown() {
	inShutdown.Store(true)
	relay.Shutdown()
	common.ShouldNotError(natnegConn.Close())
	waitGroup.Wait()

	// Save state
	mutex.Lock()
	defer mutex.Unlock()

	file, err := os.OpenFile("state/natneg_sessions.gob", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600) // batch 47: session state holds addresses; owner-only
	if err != nil {
		panic(err)
	}
	defer func() {
		common.ShouldNotError(file.Close())
	}()

	encoder := gob.NewEncoder(file)
	common.ShouldNotError(encoder.Encode(sessions))

	logging.Notice("NATNEG", "Saved", aurora.Cyan(len(sessions)), "sessions")
}

// maxSessions: far above the number of matches that can start within the 30 seconds a session lives.
var maxSessions = 4000

// consoleSessions more are kept for the addresses of consoles that are in matchmaking (batch 170).
var consoleSessions = 500

// consoleAt: a console in matchmaking has this address (tests replace it).
var consoleAt = qr2.HasConsoleAt

// roomFor reports whether addr may open another session. It takes no lock while it asks qr2.
func roomFor(addr net.Addr) bool {
	mutex.Lock()
	n := len(sessions)
	mutex.Unlock()
	if n < maxSessions {
		return true
	}
	ip := hostIP(addr.String())
	return n < maxSessions+consoleSessions && ip != nil && consoleAt(ip)
}

func handleConnection(conn net.PacketConn, addr net.Addr, buffer []byte) {
	defer waitGroup.Done()
	// One bad datagram must never take the whole backend down.
	defer func() {
		if r := recover(); r != nil {
			logging.Error("NATNEG:"+addr.String(), "Recovered from panic:", r)
		}
	}()

	// Validate the packet magic
	if len(buffer) < 12 || !bytes.Equal(buffer[:6], []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2}) {
		logging.Error("NATNEG:"+addr.String(), "Invalid packet header")
		return
	}

	// Parse the NATNEG header
	// fd fc 1e 66 6a b2 - Packet Magic
	// xx                - Version
	// xx                - Packet Type / Command
	// xx xx xx xx       - Cookie

	version := buffer[6]
	command := buffer[7]
	cookie := binary.BigEndian.Uint32(buffer[8:12])

	moduleName := "NATNEG:" + fmt.Sprintf("%08x/", cookie) + addr.String()

	var session *NATNEGSession

	if command != NNNatifyRequest && command != NNAddressCheckRequest {
		first := command == NNInitRequest || command == NNPreInitRequest
		room := first && roomFor(addr)
		mutex.Lock()
		var exists bool
		session, exists = sessions[cookie]
		if !exists {
			// Batch 167: only a console's first packets open a session, and not without end.
			if !room || !ffclimit.Allow(ffclimit.NATNEGNew, ffclimit.IPOf(addr.String())) {
				mutex.Unlock()
				return
			}
			logging.Info(moduleName, "Creating session")
			session = &NATNEGSession{
				Open:    true,
				Version: version,
				Cookie:  cookie,
				mutex:   sync.RWMutex{},
				Clients: map[byte]*NATNEGClient{},
			}
			sessions[cookie] = session

			// Session has TTL of 30 seconds
			time.AfterFunc(30*time.Second, func() {
				closeSession(moduleName, session)
			})
		}
		mutex.Unlock()

		if session.Version != version {
			logging.Error(moduleName, "Version mismatch")
			return
		}

		session.mutex.Lock()
		defer session.mutex.Unlock()
	}

	switch command {
	default:
		logging.Error(moduleName, "Received unknown command type:", aurora.Cyan(command))

	case NNInitRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_INIT"))
		session.handleInit(conn, addr, buffer[12:], moduleName, version)

	case NNInitReply:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_INITACK"))

	case NNErtTestRequest:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_ERTTEST"))

	case NNErtTestReply:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_ERTACK"))

	case NNStateUpdate:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_STATEUPDATE"))

	case NNConnectRequest:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_CONNECT"))

	case NNConnectReply:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_CONNECT_ACK"))
		session.handleConnectReply(conn, addr, buffer[12:], moduleName, version)

	case NNConnectPing:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_CONNECT_PING"))

	case NNBackupTestRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_BACKUP_TEST"))

	case NNBackupTestReply:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_BACKUP_ACK"))

	case NNAddressCheckRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_ADDRESS_CHECK"))

	case NNAddressCheckReply:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_ADDRESS_REPLY"))

	case NNNatifyRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_NATIFY_REQUEST"))

	case NNReportRequest:
		// logging.Info(moduleName, "Command:", aurora.Yellow("NN_REPORT"))
		session.handleReport(conn, addr, buffer[12:], moduleName, version)

	case NNReportReply:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_REPORT_ACK"))

	case NNPreInitRequest:
		logging.Info(moduleName, "Command:", aurora.Yellow("NN_PREINIT"))
		session.handlePreinit(conn, addr, buffer[12:], moduleName, version)

	case NNPreInitReply:
		logging.Warn(moduleName, "Received server command:", aurora.Yellow("NN_PREINIT_ACK"))
	}
}

func closeSession(moduleName string, session *NATNEGSession) {
	mutex.Lock()
	if inShutdown.Load() {
		mutex.Unlock()
		return
	}

	session.Open = false
	delete(sessions, session.Cookie)
	mutex.Unlock()

	session.mutex.Lock()
	defer session.mutex.Unlock()

	// Disconnect each client
	for _, client := range session.Clients {
		if client.ConnectingIndex == client.Index {
			continue
		}

		logging.Info(moduleName, "Disconnecting client", aurora.Cyan(client.Index))
		// Send report ack, which will cause the client to cancel
		reportAck := createPacketHeader(session.Version, NNReportReply, session.Cookie)
		reportAck = append(reportAck, 0x00, client.Index, 0x00)
		reportAck = append(reportAck, 0x00, 0x00, 0x00, 0x06, 0x00, 0x00)

		addr, err := net.ResolveUDPAddr("udp", client.NegotiateIP)
		common.ShouldNotError(err)

		_, _ = natnegConn.WriteTo(reportAck, addr)
	}

	logging.Info(moduleName, "Deleted session")
}

func getPortTypeName(portType byte) string {
	switch portType {
	default:
		return fmt.Sprintf("Unknown (0x%02x)", portType)

	case PortTypeGamePort:
		return "GamePort"

	case PortTypeNATNEG1:
		return "NATNEG1"

	case PortTypeNATNEG2:
		return "NATNEG2"

	case PortTypeNATNEG3:
		return "NATNEG3"
	}
}

var _ = common.MaybeUnused(getPortTypeName)

func (client *NATNEGClient) isMapped() bool {
	if client.NegotiateIP == "" || client.ServerIP == "" {
		return false
	}

	return true
}

func createPacketHeader(version byte, command byte, cookie uint32) []byte {
	header := []byte{0xfd, 0xfc, 0x1e, 0x66, 0x6a, 0xb2, version, command}
	return binary.BigEndian.AppendUint32(header, cookie)
}
