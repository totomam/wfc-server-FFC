package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNoShowAction(t *testing.T) {
	base := TMatch{A: "a", B: "b", State: TMPlayable, PlayableAt: t0}
	at := t0.Add(30 * time.Minute)
	for _, c := range []struct {
		name    string
		edit    func(m *TMatch)
		now     time.Time
		minutes int
		busy    bool
		want    string
	}{
		{"off", func(m *TMatch) { m.ReadyA = true }, at, 0, false, ""},
		{"time not up", func(m *TMatch) { m.ReadyA = true }, at.Add(-time.Second), 30, false, ""},
		{"only A ready", func(m *TMatch) { m.ReadyA = true }, at, 30, false, ClaimA},
		{"only B ready", func(m *TMatch) { m.ReadyB = true }, at.Add(time.Hour), 30, false, ClaimB},
		{"both ready", func(m *TMatch) { m.ReadyA, m.ReadyB = true, true }, at, 30, false, ""},
		{"neither: double no-show", func(m *TMatch) {}, at, 30, false, "flag"},
		{"already flagged", func(m *TMatch) { m.NoShowFlagged = true }, at, 30, false, ""},
		{"session being reported", func(m *TMatch) { m.ReadyA = true }, at, 30, true, ""},
		{"a session attached (they played)", func(m *TMatch) { m.ReadyA, m.SessionID = true, 5 }, at, 30, false, ""},
		{"battle wins so far", func(m *TMatch) { m.ReadyA, m.BWins = true, 1 }, at, 30, false, ""},
		{"decided", func(m *TMatch) { m.ReadyA, m.State = true, TMDone }, at, 30, false, ""},
		{"waiting", func(m *TMatch) { m.ReadyA, m.State = true, TMWaiting }, at, 30, false, ""},
		{"not opened", func(m *TMatch) { m.ReadyA, m.PlayableAt = true, time.Time{} }, at, 30, false, ""},
	} {
		m := base
		c.edit(&m)
		if got := NoShowAction(&m, c.now, c.minutes, c.busy); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The tick: a one-sided no-show forfeits (pairing post edited without pings, mod log, the bracket moves on); a
// double no-show is flagged once to the mods and stays open; nothing is ever sent as a DM. A mod's set-result
// replaces the no-show result.
func TestNoShowTick(t *testing.T) {
	b, fd, _ := restoreTestBot(t)
	b.cfgp.Load().Guilds[0].ModQueueChannel = "modq"
	tr := &Tournament{ID: 7, GuildID: testMain, Name: "Cup", Format: FormatDoubleElim, BestOf: 3, State: TStateRunning, NoShowMinutes: 15}
	ms := NewDoubleElim(4, false)
	ResolveDoubleElim(ms, players(4), nil)
	for _, m := range ms[:2] {
		m.PlayableAt, m.MsgChannel, m.MsgID = t0, "tch", "post"
	}
	ms[0].ReadyB = true // p04 ready, p01 not
	ctx := context.Background()
	now := t0.Add(15 * time.Minute)
	if !b.noShow(ctx, tr, ms[0], now, false) || ms[0].State != TMDone || ms[0].Winner != "p04" || ms[0].Loser != "p01" ||
		!ms[0].Forfeit || ms[0].DecidedBy != DecidedNoShow {
		t.Fatalf("one-sided: %+v", ms[0])
	}
	if !b.noShow(ctx, tr, ms[1], now, false) || ms[1].State != TMPlayable || !ms[1].NoShowFlagged {
		t.Fatalf("double: %+v", ms[1])
	}
	if b.noShow(ctx, tr, ms[1], now.Add(time.Hour), false) {
		t.Fatal("flagged twice")
	}
	calls := sentText(fd.take())
	if !strings.Contains(calls, "/channels/"+testModLog+"/messages") || !strings.Contains(calls, "no-show") ||
		!strings.Contains(calls, "/channels/modq/messages") || !strings.Contains(calls, "double no-show") {
		t.Fatal(calls)
	}
	if strings.Contains(calls, "/users/@me/channels") {
		t.Fatal("a DM was opened")
	}
	// The pairing posts' new text (edited by postPairings, which uses noMentions for edits).
	txt := PairingText(tr, ms[0], nil)
	if !strings.Contains(txt, "<@p04> wins the set") || !strings.Contains(txt, "within 15 minutes (no-show)") {
		t.Fatal(txt)
	}
	if txt := PairingText(tr, ms[1], nil); !strings.Contains(txt, "Neither player selected **Ready** within 15 minutes") {
		t.Fatal(txt)
	}
	ms[2].A, ms[2].B, ms[2].State, ms[2].PlayableAt = "p02", "p03", TMPlayable, t0
	if txt := PairingText(tr, ms[2], nil); !strings.Contains(txt, "Select **Ready** by <t:") {
		t.Fatal(txt)
	}
	// Off: the pairing post doesn't change (no edits of every running tournament's posts on upgrade).
	off := *tr
	off.NoShowMinutes = 0
	if txt := PairingText(&off, ms[2], nil); strings.Contains(txt, "no-show") || strings.Contains(txt, "Select **Ready** by") {
		t.Fatal(txt)
	}
	// The bracket moves on from a no-show like from any forfeit; a mod's result undoes it.
	ResolveDoubleElim(ms, players(4), nil)
	if ok, _ := CanRollback(ms, ms[0].Key, false, nil); !ok {
		t.Fatal("nothing played after it")
	}
	SetResult(ms[0], 2, 1, "mod:x")
	if ms[0].Forfeit || ms[0].Winner != "p01" {
		t.Fatalf("%+v", ms[0])
	}
}
