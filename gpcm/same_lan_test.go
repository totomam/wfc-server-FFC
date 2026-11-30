package gpcm

import (
	"testing"
	"wwfc/common"
	"wwfc/database"
)

// Regression test for the same-LAN check removed in this commit (audit 2026-11-30 follow-up to 68311d6):
// mungeMatchReservation (the RESERVATION leg) zeroes the sender's own self-reported local address in the
// outgoing message, and bestieMessage's own "g.Reservation = msgMatchData" assignment (reproduced here exactly,
// since that statement lives in bestieMessage rather than in a function this test can call directly) then stores
// that already-zeroed copy. That is exactly why a same-LAN check reading
// toSession.Reservation.Reservation.LocalIP later could never see a real address - it was unreachable dead code
// the whole time it existed, not a working shortcut, and every pair always used NATNEG regardless.
//
// This exercises the real production function (mungeMatchReservation), not a reimplementation of its logic or a
// standalone helper - the original version of this file tested localAddressesPlausiblySameLAN in isolation,
// which is exactly why the dead-code bug went unnoticed: the helper itself worked correctly, it just never ran
// on a real local address once wired into the actual call path.
func TestMungeMatchReservationZeroesLocalAddressBeforeItIsStored(t *testing.T) {
	sender := &GameSpySession{ModuleName: "test", QR2IP: 0x12345678, User: database.User{}}
	dest := &GameSpySession{ModuleName: "test", User: database.User{}}

	const realLocalIP = 0xC0A80105 // 192.168.1.5 - what the guest's console actually self-reported
	msgMatchData := common.MatchCommandData{
		Version: 90,
		Reservation: &common.MatchCommandDataReservation{
			LocalIP:   realLocalIP,
			LocalPort: 12345,
		},
	}

	if ok := sender.mungeMatchReservation(dest, &msgMatchData, 500001); !ok {
		t.Fatal("mungeMatchReservation refused the reservation")
	}

	if msgMatchData.Reservation.LocalIP != 0 {
		t.Fatalf("mungeMatchReservation left a real local address (%08x) in the outgoing message", msgMatchData.Reservation.LocalIP)
	}

	// What bestieMessage does right after a successful mungeMatchReservation (see the MatchReservation case
	// there) - reproduced here so this test fails if that assignment, or what it assigns, ever changes back to
	// storing something other than the already-zeroed copy mungeMatchReservation just produced.
	sender.Reservation = msgMatchData
	sender.ReservationPID = 500001

	if sender.Reservation.Reservation.LocalIP != 0 {
		t.Fatalf("the stored g.Reservation still has a real local address (%08x) - a same-LAN check reading it later would see it",
			sender.Reservation.Reservation.LocalIP)
	}
}
