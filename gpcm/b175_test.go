package gpcm

import (
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

func hasMessage(sent []string, want string) bool {
	return strings.Contains(strings.Join(sent, ""), want)
}

// Removing a friend ends the friendship for both; adding each other again starts it again, once.
func TestRemoveFriendEndsBothSides(t *testing.T) {
	g, r := dentalPair(t)
	g.UnitCode, r.UnitCode = UnitCodeDS, UnitCodeDS
	g.User.GsbrCode, r.User.GsbrCode = "VDEE0001", "VDEE0002"
	g.removeFriend(common.GameSpyCommand{OtherValues: map[string]string{"delprofileid": "9002"}})
	if g.isFriendAdded(9002) || g.isFriendAuthorized(9002) || r.isFriendAuthorized(9001) {
		t.Fatal("still friends:", g.FriendList, g.AuthFriendList, r.AuthFriendList)
	}
	if !r.isFriendAdded(9001) {
		t.Fatal("the other player's own list changed")
	}
	if !hasMessage(takeSent(92), logOutMessage) {
		t.Fatal("the other console was not told")
	}
	r.bestieMessage(common.GameSpyCommand{CommandValue: "1", OtherValues: map[string]string{"t": "9001", "msg": "GPCM90vMAT\x04"}})
	if sent := takeSent(91); len(sent) != 0 {
		t.Fatalf("a message got through: %q", sent)
	}
	g.addFriend(common.GameSpyCommand{OtherValues: map[string]string{"newprofileid": "9002"}})
	if len(g.AuthFriendList) != 1 || len(r.AuthFriendList) != 1 || !g.isFriendAuthorized(9002) || !r.isFriendAuthorized(9001) {
		t.Fatal("not friends again:", g.AuthFriendList, r.AuthFriendList)
	}
}

// RESV_OK needs a reservation of the other player; RESV_WAIT and RESV_DENY go through as before.
func TestResvOKNeedsReservation(t *testing.T) {
	g, r := dentalPair(t)
	asked := false
	old := processGPResvOK
	processGPResvOK = func(int, common.MatchCommandDataReservation, common.MatchCommandDataResvOK, uint64, uint32, uint64, uint32) bool {
		asked = true
		return false
	}
	defer func() { processGPResvOK = old }()
	g.QR2IP, r.QR2IP = 0x11, 0x22
	r.Reservation = common.MatchCommandData{Version: 90, Reservation: &common.MatchCommandDataReservation{}}
	r.ReservationPID = 9003 // somebody else
	ok := common.MatchCommandData{Version: 90, ResvOK: &common.MatchCommandDataResvOK{}}
	if g.mungeMatchReservationResult(common.MatchResvOK, r, &ok, 9002) || asked {
		t.Fatal("RESV_OK without a reservation taken")
	}
	noErrorSent(t, 91, "RESV_OK without a reservation")
	wait := common.MatchCommandData{Version: 90}
	if !g.mungeMatchReservationResult(common.MatchResvWait, r, &wait, 9002) || !g.mungeMatchReservationResult(common.MatchResvDeny, r, &wait, 9002) {
		t.Fatal("RESV_WAIT or RESV_DENY refused")
	}
	if r.ReservationPID = 9001; g.mungeMatchReservationResult(common.MatchResvOK, r, &ok, 9002) || !asked {
		t.Fatal("RESV_OK for a reservation did not reach QR2")
	}
}

// A name longer than the limit is not stored; the other field and normal names are.
func TestProfileNameLimit(t *testing.T) {
	g, _ := dentalPair(t)
	var got map[string]string
	old := saveProfile
	saveProfile = func(_ *database.User, data map[string]string) error { got = data; return nil }
	defer func() { saveProfile = old }()
	g.updateProfile(common.GameSpyCommand{OtherValues: map[string]string{
		"firstname": strings.Repeat("a", maxProfileName+1), "lastname": strings.Repeat("b", maxProfileName)}})
	if _, ok := got["firstname"]; ok || len(got["lastname"]) != maxProfileName {
		t.Fatal(got)
	}
}
