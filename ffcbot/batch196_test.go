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

// A level role with a copy of @everyone's permissions (made before batch 196) loses them; one a server gave a permission of its own stays.
func TestLevelRolesWithoutPermissionsPostgres(t *testing.T) {
	b, rd, _, s := bot17b(t)
	ctx := context.Background()
	roles := []string{`{"id":"` + testMain + `","name":"@everyone","permissions":"1024"}`}
	for r := 1; r <= MaxRank; r++ {
		id, perm := "p"+strconv.Itoa(r), "0"
		if r == 1 {
			perm = "1024"
		} else if r == 2 {
			perm = "3072"
		}
		if err := s.SetRankRole(ctx, testMain, r, id); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, `{"id":"`+id+`","name":"FFC Level `+strconv.Itoa(r)+`","permissions":"`+perm+`","position":`+strconv.Itoa(r)+`}`)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DELETE FROM rank_roles WHERE guild_id = $1 AND role_id LIKE 'p%'", testMain)
	})
	rd.set("GET /api/v9/guilds/"+testMain+"/roles", 200, "["+strings.Join(roles, ",")+"]")
	if _, err := b.ensureRankRoles(ctx, testMain); err != nil {
		t.Fatal(err)
	}
	calls := rd.take()
	if c := callsTo(calls, "PATCH", "/guilds/"+testMain+"/roles/p1"); len(c) != 1 || !strings.Contains(c[0].Body, `"permissions":"0"`) {
		t.Fatal(sentText(calls))
	}
	if c := callsTo(calls, "PATCH", "/guilds/"+testMain+"/roles/p2"); len(c) != 0 {
		t.Fatal(c)
	}
}
