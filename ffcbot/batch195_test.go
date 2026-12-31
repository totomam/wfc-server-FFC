package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// Five levels: the bot deletes the roles it made for levels 6-10, but not one somebody has turned into something else, and
// tries again after a failure. Levels 1-5 keep their roles.
func TestOldLevelRolesGoPostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	rd := &routeDiscord{routes: map[string]string{}, gone: map[string]bool{}}
	b.s.Client = &http.Client{Transport: rd}
	// What Discord copies into a role made without naming permissions: @everyone's of that moment. The server has taken some away since.
	roles := []string{`{"id":"main","name":"@everyone","position":0,"permissions":"66560"}`}
	for r := 1; r <= 10; r++ {
		id := "r" + strconv.Itoa(r)
		if err := s.SetRankRole(ctx, testMain, r, id); err != nil {
			t.Fatal(err)
		}
		name, perm := "FFC Level "+strconv.Itoa(r), "104324673"
		switch r {
		case 8:
			name = "Champions" // renamed by the server
		case 9:
			perm = "104332865" // the server let it manage messages
		case 10:
			continue // deleted by hand
		}
		roles = append(roles, `{"id":"`+id+`","name":"`+name+`","position":`+strconv.Itoa(r)+`,"permissions":"`+perm+`"}`)
	}
	rd.set("GET /guilds/main/roles", "["+strings.Join(roles, ",")+"]")
	rd.mu.Lock()
	rd.gone["DELETE /guilds/main/roles/r7"] = true // Discord says no
	rd.mu.Unlock()
	if got, err := b.ensureRankRoles(ctx, testMain); err != nil || len(got) != MaxRank {
		t.Fatal(got, err)
	}
	if left, err := s.RankRoles(ctx, testMain); err != nil || len(left) != MaxRank+1 || left[7] != "r7" {
		t.Fatal("after a failed deletion: ", left, err)
	}
	rd.mu.Lock()
	rd.gone = map[string]bool{}
	rd.mu.Unlock()
	got, err := b.ensureRankRoles(ctx, testMain)
	if err != nil || len(got) != MaxRank || got[5] != "r5" {
		t.Fatal(got, err)
	}
	out := sentText(rd.take())
	for _, id := range []string{"r6", "r7"} {
		if !strings.Contains(out, "DELETE /api/v9/guilds/main/roles/"+id) {
			t.Errorf("%s was not deleted: %s", id, out)
		}
	}
	if n := strings.Count(out, "DELETE "); n != 3 || strings.Contains(out, "POST ") { // r6, r7 refused, r7
		t.Errorf("%d deletions: %s", n, out)
	}
	left, err := s.RankRoles(ctx, testMain)
	if err != nil || len(left) != MaxRank {
		t.Fatal(left, err)
	}
	if _, err := b.ensureRankRoles(ctx, testMain); err != nil {
		t.Fatal(err)
	}
	if out := sentText(rd.take()); strings.Contains(out, "DELETE ") || strings.Contains(out, "PATCH ") || strings.Contains(out, "POST ") {
		t.Errorf("the second sync changes something: %s", out)
	}
}

// A name the server gives the linked role stays, also when the bot makes it unmentionable again; a new name in the config wins once.
func TestLinkedRoleKeepsServerName(t *testing.T) {
	b, rd, _, kv := routedBot(t)
	ctx := context.Background()
	name := func(n string) {
		cfg := *b.cfg()
		cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
		cfg.Guilds[0].LinkedRole = n
		b.cfgp.Store(&cfg)
	}
	step := func(what, role, want string) {
		t.Helper()
		rd.set("GET /guilds/main/roles", role)
		b.giveLinkedRole(ctx, "1")
		out := sentText(rd.take())
		if strings.Contains(out, "PATCH ") != (want != "") || !strings.Contains(out, want) || strings.Contains(out, "POST ") {
			t.Errorf("%s: %s", what, out)
		}
	}
	rd.set("GET /guilds/main/members/1", `{"user":{"id":"1"},"roles":["r1"]}`)
	rd.set("GET /guilds/main/roles", `[]`)
	rd.set("POST /guilds/main/roles", `{"id":"r1","name":"Fighter"}`)
	name("Fighter")
	b.giveLinkedRole(ctx, "1")
	rd.take()
	if kv.m[metaLinkedRole+"main"] != "r1" || kv.m[metaLinkedName+"main"] != "Fighter" {
		t.Fatal(kv.m)
	}
	step("renamed by the server", `[{"id":"r1","name":"Warriors"}]`, "")
	step("made mentionable", `[{"id":"r1","name":"Warriors","mentionable":true}]`, `{"name":"Warriors","mentionable":false}`)
	name("Battlers")
	step("renamed in the config", `[{"id":"r1","name":"Warriors"}]`, `{"name":"Battlers","mentionable":false}`)
	step("and by the server again", `[{"id":"r1","name":"Heroes"}]`, "")
}
