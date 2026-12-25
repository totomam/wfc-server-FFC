package gamestats

import (
	"testing"

	"wwfc/common"
)

// An authp before the auth is answered like any other refused one.
func TestAuthpBeforeAuth(t *testing.T) {
	token := common.NASAuthToken{UserID: 4242}
	copy(token.GsbrCode[:], "VDEEAAAAAAA")
	g := &GameStatsSession{ModuleName: "test"}
	g.authp(common.GameSpyCommand{Command: "authp", OtherValues: map[string]string{"authtoken": token.Marshal(), "lid": "0"}})
	if g.Authenticated || len(g.WriteBuffer) == 0 {
		t.Errorf("authenticated %v, answer of %d bytes", g.Authenticated, len(g.WriteBuffer))
	}
}
