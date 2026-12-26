package qr2

import (
	"encoding/binary"
	"testing"
	"time"
	"wwfc/common"
)

// TestSendClientMessageBadRating (O1-5): a match command from a session whose
// rating is invalid takes the checkValidRating branch of setProfileID, which
// unlocks and re-locks the global mutex. SendClientMessage must hold the mutex
// there, or the process dies with "sync: unlock of unlocked mutex".
func TestSendClientMessageBadRating(t *testing.T) {
	const (
		senderPID = 7001
		qr2IP     = 0x01020304 // 1.2.3.4
		qr2Port   = 0x1234
		searchID  = 77
	)
	type kick struct {
		pid    uint32
		reason string
	}
	kicks := make(chan kick, 1)
	old := gpErrorCallback
	gpErrorCallback = func(pid uint32, e string) {
		// The callback must be able to take the mutex.
		mutex.Lock()
		mutex.Unlock()
		kicks <- kick{pid, e}
	}
	defer func() { gpErrorCallback = old }()

	receiver := &Session{Authenticated: true, Data: map[string]string{"dwc_pid": "7002", "gamename": "mariokartwii"},
		login: &LoginInfo{ProfileID: 7002, DeviceAuthenticated: true}}
	sender := &Session{Authenticated: true, Data: map[string]string{"gamename": "mariokartwii", "rk": "vs", "ev": "0"}}
	senderKey := (uint64(qr2Port) << 32) | uint64(qr2IP)

	mutex.Lock()
	sessionBySearchID[searchID] = receiver
	sessions[senderKey] = sender
	logins[senderPID] = &LoginInfo{ProfileID: senderPID, GPPublicIP: "1.2.3.4:29900", DeviceAuthenticated: true}
	mutex.Unlock()
	defer func() {
		mutex.Lock()
		delete(sessionBySearchID, searchID)
		delete(sessions, senderKey)
		delete(logins, senderPID)
		mutex.Unlock()
	}()

	msg := make([]byte, 0x14)
	copy(msg, "SBCM")
	binary.LittleEndian.PutUint32(msg[0x04:], 3)
	msg[8] = 0x01 // match command
	msg[9] = 0    // no payload
	binary.LittleEndian.PutUint16(msg[0x0A:], qr2Port)
	binary.BigEndian.PutUint32(msg[0x0C:], qr2IP)
	binary.LittleEndian.PutUint32(msg[0x10:], senderPID)

	SendClientMessage("1.2.3.4:5000", searchID, msg)

	select {
	case k := <-kicks:
		if k != (kick{senderPID, "invalid_elo"}) {
			t.Fatalf("gpErrorCallback = %v, want (%d, invalid_elo)", k, senderPID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gpErrorCallback was not called")
	}
	if sender.login != nil {
		t.Fatal("sender got a login despite the invalid rating")
	}
	// The mutex must be free again.
	mutex.Lock()
	mutex.Unlock()
}

// TestProcessClientMessageResvOKNilReservation (audit fix): a RESV_OK from sender reaches a receiver whose own
// Reservation.Reservation is nil - not because its ReservationID happens to match sender.SearchID, but because
// the receiver never recorded a reservation with anyone at all. processClientMessage's "avoid a room deadlock"
// fallthrough (sender and receiver share a group) used to let this through into
// processResvOK(..., *receiver.Reservation.Reservation, ...), a guaranteed nil pointer dereference. It must now
// be dropped instead - a panic here would have killed the whole backend process for every other player too.
//
// Calls processClientMessage directly, not through SendClientMessage: SendClientMessage now has its own
// top-level recover (this same audit round), which would otherwise mask this exact panic and make the test
// pass regardless of whether the nil guard below is present.
func TestProcessClientMessageResvOKNilReservation(t *testing.T) {
	group := &Group{}
	receiver := &Session{
		Data:         map[string]string{"dwc_pid": "7102"},
		groupPointer: group,
		// Reservation left at its zero value: Reservation.Reservation is nil, as if this receiver never
		// recorded a reservation with anyone. Version is set to match the RESV_OK below so the version check
		// doesn't return first and mask the bug this test guards against.
		Reservation: common.MatchCommandData{Version: 3},
		// Deliberately NOT sender.SearchID (0, the zero value below) - both the ID mismatch and the nil
		// Reservation.Reservation independently trigger the vulnerable fallthrough.
		ReservationID: 999999,
	}
	sender := &Session{groupPointer: group}

	matchData := common.MatchCommandData{Version: 3, ResvOK: &common.MatchCommandDataResvOK{}}
	message := []byte{0, 0, 0, 0, 0, 0, 0, 0, common.MatchResvOK}

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("processClientMessage panicked on a RESV_OK with no receiver reservation: %v", r)
			}
		}()
		processClientMessage("TEST", sender, receiver, message, false, matchData)
	}()

	// Not treated as a match: the receiver's reservation state must be untouched.
	if receiver.ReservationID != 999999 {
		t.Fatalf("expected receiver.ReservationID untouched, got %d", receiver.ReservationID)
	}

	// The mutex must be free again (processClientMessage releases it via defer).
	mutex.Lock()
	mutex.Unlock()
}
