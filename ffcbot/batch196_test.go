package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// A server that had five levels gets the sixth role: without permissions, not mentionable, and nothing else changes.
func TestSixthLevelRolePostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	ctx := context.Background()
	rd := &routeDiscord{routes: map[string]string{}, gone: map[string]bool{}}
	b.s.Client = &http.Client{Transport: rd}
	var roles []string
	for r := 1; r <= 5; r++ {
		id := "r" + strconv.Itoa(r)
		if err := s.SetRankRole(ctx, testMain, r, id); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, `{"id":"`+id+`","name":"Named `+strconv.Itoa(r)+`","position":`+strconv.Itoa(r)+`}`)
	}
	rd.set("GET /guilds/main/roles", "["+strings.Join(roles, ",")+"]")
	rd.set("POST /guilds/main/roles", `{"id":"r6","name":"FFC Level 6","position":1}`)
	got, err := b.ensureRankRoles(ctx, testMain)
	if err != nil || len(got) != MaxRank || got[6] != "r6" {
		t.Fatal(got, err)
	}
	out := sentText(rd.take())
	if strings.Count(out, "POST ") != 1 || !strings.Contains(out, `"name":"FFC Level 6"`) || !strings.Contains(out, `"permissions":"0"`) || !strings.Contains(out, `"mentionable":false`) ||
		strings.Contains(out, "DELETE ") || strings.Contains(out, `"name":"FFC Level 1"`) {
		t.Fatal(out)
	}
}
