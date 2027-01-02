package relay

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"wwfc/battlebot"
	"wwfc/ffcmatch"
)

// Batch 194: 33 is in both teams and the best pick by far, and still no player meets it in three battles in a row.
func TestB194SameVivosaurRests(t *testing.T) {
	for limit, want := range map[int]int{0: 5, 2: 2, 1: 1, -1: 5} {
		func() {
			setBotTimingForTest(t)
			botConfigForTest(t, 6)
			pool := filepath.Join(t.TempDir(), "teams.json")
			five := `"kaseki":[904,904,904],"roster_kaseki":[904,904,904,904,904]`
			if err := os.WriteFile(pool, []byte(`{"teams":[{"rows":[33,140,128],"roster_rows":[33,140,128,93,137],`+five+`},{"rows":[33,1,2],"roster_rows":[33,1,2,6,10],`+five+`}]}`), 0o644); err != nil {
				t.Fatal(err)
			}
			c := ffcmatch.GetConfig()
			c.BattleBotTeams, c.BattleBotCounterPick, c.BattleBotSameVivosaur = []string{pool}, writeTrioModelForTest(t, map[int]float32{33: 5}), limit
			ffcmatch.SetConfigForTest(c)
			battlebot.ResetPoolForTest()
			battlebot.ResetMemoryForTest()
			defer battlebot.ResetMemoryForTest()
			r, _, ds := startBotMatch(t, 600000194)
			defer r.Close()
			defer ds.conn.Close()
			ds.dwcHandshake()
			ds.lobby(true)
			r.mu.Lock()
			b := onlyBot(r)
			r.mu.Unlock()
			run, most := 0, 0
			for battle := 1; battle <= 5; battle++ {
				if battle > 1 {
					ds.hostCommand("attack")
					ds.sendApp(dsf("turnReady"))
					ds.expect(idTurnReady)
					ds.sendApp(dsf("rematch"))
					ds.expect(idPost)
					ds.expect(idPost)
					ds.sendApp(dsf("rematch"))
					ds.lobby(false)
				}
				three, note := b.ai.lastPick()
				if !slices.Contains(three[:], 33) {
					run = 0
					continue
				}
				if run++; run > most {
					most = run
				}
				if want > 0 && run > want {
					t.Errorf("limit %d, battle %d: 33 for the %dth time in a row (%s)", limit, battle, run, note)
				}
			}
			if most != want {
				t.Errorf("limit %d: 33 at most %d times in a row, want %d", limit, most, want)
			}
		}()
	}
}
