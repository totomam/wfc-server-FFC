package natneg

import (
	"encoding/binary"
	"math/rand"
	"net"
	"strconv"
	"sync"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcmatch"
	"wwfc/ffcplay"
	"wwfc/logging"
	"wwfc/qr2"
	"wwfc/relay"
	"wwfc/relay/xplay"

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
	// connectUnknownTries (batch 176): when an address has no console in matchmaking.
	connectUnknownTries = 8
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
			// Cross-region relay (batch 68): decide once whether this pair goes through the server relay. When
			// it does, both consoles are handed the relay's address instead of each other's. Off / same-region
			// / unresolved all leave this "", i.e. normal direct P2P with no behaviour change.
			if session.RelayEndpoint == "" {
				var state, why string
				session.RelayEndpoint, state, why = relayEndpointFor(moduleName, sender, destination)
				noteBattleRelay(session.Cookie, sender, destination, state, why) // batch 89: the battle record's relay columns
			}
			relayEndpoint := session.RelayEndpoint

			// Batch 78: the same-home decision only for a direct match. For a relayed one the local address is
			// never sent, so recording it as a local-address attempt would store the relay's result as that.
			var att *sameHomeAttempt
			if relayEndpoint == "" {
				att = session.decideSameHome(moduleName, sender, destination)
			}
			useLocal := att != nil && att.useLocal

			fast, slow, fastTries, maxTries := connectResend, connectSlowResend, connectFastTries, connectMaxTries
			if !consoleAt(hostIP(sender.NegotiateIP)) || !consoleAt(hostIP(destination.NegotiateIP)) {
				maxTries = min(maxTries, connectUnknownTries)
			}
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
						sender.sendConnectRequestPacket(natnegConn, destination, session.Version, useLocal, relayEndpoint)
					}

					if !sender.ConnectAck && sender.ConnectingIndex == destination.Index {
						check = true
						destination.sendConnectRequestPacket(natnegConn, sender, session.Version, useLocal, relayEndpoint)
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

// relayEndpointFor decides whether this pair should go through the server cross-region relay. It resolves
// each console's profile and region from its public address (the same qr2 lookup same-home uses), and if the
// relay is running and the pairing is two different FFC regions, registers the pair with the relay and
// returns the relay's public address for both consoles. It returns "" — meaning normal direct P2P — in every
// other case, including when either side cannot be resolved, so a detection miss never breaks a normal match.
// Batch 89: state is the battle record's relay_state (database.RelayState*) and why, for a fallback, the reason the
// pair was sent direct.
func relayEndpointFor(moduleName string, sender, destination *NATNEGClient) (endpoint, state, why string) {
	r := relay.Default()
	if r == nil || !ffcmatch.GetConfig().RelayCrossRegion {
		return "", database.RelayStateNone, "" // relay not running, or engagement switched off (live, re-read every ~5s)
	}
	pidA, okA := qr2.ProfileIDByAddr(sender.ServerIP)
	pidB, okB := qr2.ProfileIDByAddr(destination.ServerIP)
	if !okA || !okB || pidA == pidB {
		// Relay is on but a peer's profile did not resolve: the pair goes direct, which crashes a real
		// cross-region match. Rare, but log it (no addresses) so the melonDS test shows if it happens.
		if !okA || !okB {
			logging.Warn(moduleName, "Relay on but a natneg peer's profile did not resolve; pair goes direct")
		}
		return "", database.RelayStateNone, ""
	}
	gameA, gameB := qr2.GameCodeOf(pidA), qr2.GameCodeOf(pidB)
	if gameA == "" || gameB == "" {
		logging.Warn(moduleName, "Relay on but a natneg peer's region is unknown; pair goes direct")
		return "", database.RelayStateNone, ""
	}
	a, errA := strconv.ParseUint(pidA, 10, 32)
	b, errB := strconv.ParseUint(pidB, 10, 32)
	if errA != nil || errB != nil {
		return "", database.RelayStateNone, ""
	}
	if !ffcmatch.RelayAllowedForPair(gameA, gameB, uint32(a), uint32(b)) {
		return "", database.RelayStateNone, "" // not cross-region (and relay_all off), feature off, or not in the test allowlist
	}
	cross := ffcmatch.CrossRegionCodes(gameA, gameB)
	if !cross && relay.DirectFallback(uint32(a), uint32(b)) {
		// Batch 79: this pair's last relayed attempt failed; this one goes direct so the retry connects.
		logging.Notice(moduleName, "A/B same-region arm=fallback_direct a="+pidA+" b="+pidB)
		return "", database.RelayStateFallback, relay.FallbackWhy(uint32(a), uint32(b))
	}
	if !cross {
		// Batch 77 A/B test: a random share of same-region battles relays, the rest go direct (control). The arm
		// is logged for every battle (profile ids only) so the two groups can be compared afterwards.
		// Batch 78: the safety switch wins over a pair's held group (a failing pair that keeps retrying must go
		// direct while it is paused), and "direct_paused" is never held past the pause.
		arm, fresh := "direct_paused", true
		if r.SameRegionAllowed() {
			arm, fresh = abArmForPair(uint32(a), uint32(b), time.Now(), func() string {
				return abArm(true, ffcmatch.GetConfig().RelayAllShare(), abRoll())
			})
		}
		if fresh {
			logging.Notice(moduleName, "A/B same-region arm="+arm+" a="+pidA+" b="+pidB)
		}
		if arm != "relay" {
			return "", database.RelayStateNotSelected, "" // A/B control group, or the batch 76 safety pause
		}
	}
	r.ExpectPairFrom(sender.Cookie, uint32(a), hostIP(sender.ServerIP), regionOf(gameA), uint32(b), hostIP(destination.ServerIP), regionOf(gameB))
	what := "Cross-region relay for"
	if !cross {
		what = "Same-region relay (recording) for"
	}
	logging.Notice(moduleName, what, aurora.BrightCyan(pidA), "and", aurora.BrightCyan(pidB))
	return r.Endpoint(), database.RelayStateRelayed, ""
}

// noteBattleRelay (batch 89) hands the relay decision and the session cookie to the open battle record of the two
// consoles' profiles (ffcplay; nothing when they do not resolve or no battle is open, e.g. a battle bot's session).
// Memory only: the row is written when the battle ends.
func noteBattleRelay(cookie uint32, sender, destination *NATNEGClient, state, why string) {
	a, errA := strconv.ParseUint(sender.profile(), 10, 32) // batch 104: also when its QR2 session is gone already
	b, errB := strconv.ParseUint(destination.profile(), 10, 32)
	if errA != nil || errB != nil {
		return
	}
	battleRelayNoted(uint32(a), uint32(b), cookie, state, why)
}

// battleRelayNoted is ffcplay.NatnegRelay (a test replaces it).
var battleRelayNoted = ffcplay.NatnegRelay

// abArm assigns a same-region battle: "direct_paused" while the batch 76 safety switch is paused (not part of the
// test), else "relay" for roll (0-99) below share, else "direct".
func abArm(allowed bool, share, roll int) string {
	switch {
	case !allowed:
		return "direct_paused"
	case share >= 100 || roll < share:
		return "relay"
	default:
		return "direct"
	}
}

// The A/B group is decided once per pair of profiles and kept for abStick, so a re-run of connection setup in
// the same session (a direct attempt leaves RelayEndpoint empty) or a natneg retry in a new session lands in
// the same group and is logged once (builder review of batch 77).
var (
	abStick  = 5 * time.Minute
	abMu     sync.Mutex
	abByPair = map[[2]uint32]abEntry{}
)

type abEntry struct {
	arm   string
	until time.Time
}

// abArmForPair returns the pair's group, deciding it with decide (and reporting fresh=true) only when the pair
// has none or it expired. Each use extends the hold so a long run of retries keeps one group.
func abArmForPair(a, b uint32, now time.Time, decide func() string) (arm string, fresh bool) {
	if a > b {
		a, b = b, a
	}
	k := [2]uint32{a, b}
	abMu.Lock()
	defer abMu.Unlock()
	if e, ok := abByPair[k]; ok && now.Before(e.until) {
		abByPair[k] = abEntry{e.arm, now.Add(abStick)}
		return e.arm, false
	}
	if len(abByPair) > 4096 {
		for key, e := range abByPair {
			if !now.Before(e.until) {
				delete(abByPair, key)
			}
		}
	}
	arm = decide()
	abByPair[k] = abEntry{arm, now.Add(abStick)}
	return arm, true
}

// abRoll returns 0-99 for the batch 77 A/B assignment (a var so tests can fix it).
var abRoll = func() int { return rand.Intn(100) }

// regionOf maps an FFC game code to the transcoder's region. RelayWanted has already confirmed the code is
// one of the two FFC releases, so anything but the JP code is the US side.
func regionOf(gameCode string) xplay.Region {
	if gameCode == ffcmatch.GameCodeJP {
		return xplay.JP
	}
	return xplay.US
}

// sendConnectRequestPacket tells destination where to reach client: client's public address, or with useLocal
// (same-home pair, same_home.go) the private address client reported in its INIT. For a relayed cross-region
// match, relayEndpoint is non-empty and both consoles are pointed at the relay instead (batch 68).
func (client *NATNEGClient) sendConnectRequestPacket(conn net.PacketConn, destination *NATNEGClient, version byte, useLocal bool, relayEndpoint string) {
	peerAddr := client.ServerIP
	if useLocal {
		peerAddr = client.LocalIP
	}
	if relayEndpoint != "" {
		peerAddr = relayEndpoint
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
	common.MaybeUnused(conn, version)

	if len(buffer) < 2 {
		logging.Error(moduleName, "Invalid packet size")
		return
	}

	// portType := buffer[0]
	clientIndex := buffer[1]
	// useGamePort := buffer[2]
	// localIPBytes := buffer[3:7]

	if client, exists := session.Clients[clientIndex]; exists {
		if !sameClient(addr, client.NegotiateIP) {
			logging.Warn(moduleName, "CONNECT_ACK for client", aurora.BrightCyan(clientIndex), "from another network; ignored")
			return
		}
		client.ConnectAck = true
	}
}

// sameClient: addr is in the network of known, an address the client used before ("" = none yet).
func sameClient(addr net.Addr, known string) bool {
	a, b := hostIP(addr.String()), hostIP(known)
	return a == nil || b == nil || common.SameNetwork(a.String(), b.String())
}

// hostIP is the IP of an "ip:port" address, or nil (batch 82: the relay pins each profile to it).
func hostIP(addr string) net.IP {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	return net.ParseIP(h)
}
