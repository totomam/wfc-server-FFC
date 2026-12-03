package gpcm

import (
	"errors"
	"os"
	"testing"

	"wwfc/common"
	"wwfc/database"
)

func TestStuckLoginReason(t *testing.T) {
	cases := []struct {
		u    database.User
		err  error
		want string
	}{
		{database.User{Created: true}, nil, ""}, // genuine first login
		{database.User{Created: true, PriorProfileId: 7}, nil, "new_profile_on_console_with_profile"},
		{database.User{Created: false, PriorProfileId: 7}, nil, ""}, // existing profile logs in
		{database.User{}, database.ErrProfileIDInUse, "requested_profile_id_in_use"},
		{database.User{}, database.ErrReservedProfileIDRange, "requested_profile_id_reserved"},
		{database.User{}, errors.New("db down"), ""},
	}
	for _, c := range cases {
		if got, _ := stuckLoginReason(c.u, c.err); got != c.want {
			t.Errorf("%+v %v: %q, want %q", c.u, c.err, got, c.want)
		}
	}
}

// The real error 60000 shapes through LoginUserToGPCM (live Postgres, FFC_TEST_PG=1, local wwfc/CHANGEME@127.0.0.1):
// a console with a profile logs in with profile id 0 under a game code the server has not seen for it (new throwaway
// profile, prior profile reported), and a save asks for a profile id that belongs to another console (refused).
func TestStuckLoginRealFlowPostgres(t *testing.T) {
	if os.Getenv("FFC_TEST_PG") != "1" {
		t.Skip("FFC_TEST_PG != 1")
	}
	cfg := common.Config{Username: "wwfc", Password: "CHANGEME", DatabaseAddress: "127.0.0.1", DatabaseName: "wwfc"}
	d := database.Start(cfg)
	defer d.Close()
	d.UpdateTables()
	const console, other = 88812360001, 88812360002
	clean := func() { _ = d.DeleteUsersForTest(console, other) }
	clean()
	defer clean()

	first, err := d.LoginUserToGPCM(console, "VDEE", 0, false, 0, "", "", false)
	if err != nil || !first.Created {
		t.Fatal("first login", first, err)
	}
	if r, ok := stuckLoginReason(first, nil); ok {
		t.Fatal("a genuine first login flagged", r)
	}
	again, err := d.LoginUserToGPCM(console, "VDEE", 0, false, 0, "", "", false)
	if err != nil || again.Created {
		t.Fatal("returning login", again, err)
	}
	if r, ok := stuckLoginReason(again, nil); ok {
		t.Fatal("a normal returning login flagged", r)
	}
	// same console, profile id 0, a game code it has no row for -> new throwaway profile next to the first one
	throw, err := d.LoginUserToGPCM(console, "VDEF", 0, false, 0, "", "", false)
	if err != nil || !throw.Created || throw.PriorProfileId != first.ProfileId {
		t.Fatal("throwaway login", throw, err)
	}
	if r, _ := stuckLoginReason(throw, nil); r != "new_profile_on_console_with_profile" {
		t.Fatal("throwaway not flagged:", r)
	}
	// a save remembering a profile id that now belongs to another console -> refused, flagged
	const legacy = 123450001 // ids from the sequence are >= 1e9 (reserved for requests); legacy ids are below
	if own, err := d.LoginUserToGPCM(console, "VDEG", legacy, false, 0, "", "", false); err != nil || own.ProfileId != legacy {
		t.Fatal("legacy profile", own, err)
	}
	u, err := d.LoginUserToGPCM(other, "VDEE", legacy, false, 0, "", "", false)
	if r, _ := stuckLoginReason(u, err); r != "requested_profile_id_in_use" {
		t.Fatal("in-use request not flagged:", r, err)
	}
	u, err = d.LoginUserToGPCM(other, "VDEE", first.ProfileId, false, 0, "", "", false)
	if r, _ := stuckLoginReason(u, err); r != "requested_profile_id_reserved" {
		t.Fatal("reserved-range request not flagged:", r, err)
	}
}
