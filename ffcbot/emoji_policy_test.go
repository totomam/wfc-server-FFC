package main

// Emoji policy (owner, 2026-12-14: "No emojis, they are cringe. Use only in game elements"). Adapted from the red-team
// test of 2026-12-14 (rt_policy_emoji_test.go): every string and rune literal of the bot's non-test Go files (comments
// are ignored), the shipped data and example config, and the text of the main Discord surfaces (role and channel
// names, button and select labels, embeds, the mod log) must be free of Unicode emoji (emoji_policy.go). The game's
// own icons (vivo_emoji.go) are application emojis ("<:ffc_lp:id>"), not Unicode, and stay allowed.

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestEmojiRunes(t *testing.T) {
	for _, s := range []string{"✅", "❌", "⚠️", "⚠", "✔", "✖", "☑", "✗", "🏆", "👑", "⏰", "⏳", "⌛", "⏱", "⏭", "⚔", "⚖",
		"1️⃣", "#⃣", "🇫🇷", "🔟", "👍🏽", "👨‍👩‍👧", "ℹ", "↩", "⭐", "⬆", "◀️", "▶️", "️", "🟢", "⚪", "🗓", "♻"} {
		if !hasEmoji(s) {
			t.Errorf("%q (%U) not seen as emoji", s, []rune(s))
		}
	}
	for _, s := range []string{"·", "—", "–", "→", "↑", "↓", "↳", "•", "«", "»", "…", "≈", "−", "±", "★", "☆", "━", "─",
		"│", "▰", "▱", "▾", "◀", "▶", "›", "”", "#1", "<:ffc_lp:123>", "Bo3 3–2",
		"✓", "✓ **Agree**"} { // U+2713, the plain check mark: allowed by the owner (2026-12-15), only that code point

		if hasEmoji(s) {
			t.Errorf("%q (%U) seen as emoji", s, []rune(s))
		}
	}
	if got := stripEmoji("Linked ✅"); got != "Linked" {
		t.Errorf("stripEmoji: %q", got)
	}
	if got := stripEmoji("✅  Linked ✔️ role"); got != "Linked role" {
		t.Errorf("stripEmoji: %q", got)
	}
}

// TestNoUnicodeEmojiInBotText: no string or rune literal of the bot carries an emoji. Every role name, channel name,
// button and select label, embed text and mod-log line the bot builds comes from these literals (or from the
// config and data files checked below).
func TestNoUnicodeEmojiInBotText(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) < 50 {
		t.Fatalf("glob: %v (%d files)", err, len(files))
	}
	fset := token.NewFileSet()
	var hits []string
	scanned := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || (lit.Kind != token.STRING && lit.Kind != token.CHAR) {
				return true
			}
			scanned++
			var s string
			if lit.Kind == token.CHAR {
				r, _, _, err := strconv.UnquoteChar(lit.Value[1:len(lit.Value)-1], '\'')
				if err != nil {
					t.Errorf("%s: can't read %s", fset.Position(lit.Pos()), lit.Value)
					return true
				}
				s = string(r)
			} else if s, err = strconv.Unquote(lit.Value); err != nil {
				t.Errorf("%s: can't read %s", fset.Position(lit.Pos()), lit.Value)
				return true
			}
			if hasEmoji(s) {
				hits = append(hits, fset.Position(lit.Pos()).String()+" "+emojiOf(s))
			}
			return true
		})
	}
	if scanned < 1000 {
		t.Fatalf("only %d literals scanned", scanned)
	}
	sort.Strings(hits)
	if len(hits) > 0 {
		t.Errorf("%d literals carry Unicode emoji (rule: none; use the game's icons or words):\n  %s", len(hits), strings.Join(hits, "\n  "))
	}
}

// TestNoUnicodeEmojiInDataFiles: the shipped data and the example config (role and channel names, vivosaur text).
func TestNoUnicodeEmojiInDataFiles(t *testing.T) {
	paths := []string{"ffcbot.example.json"}
	_ = filepath.WalkDir("data", func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			switch strings.ToLower(filepath.Ext(p)) {
			case ".tsv", ".json", ".txt", ".csv", ".md":
				paths = append(paths, p)
			}
		}
		return nil
	})
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range strings.Split(string(b), "\n") {
			if hasEmoji(line) {
				t.Errorf("%s:%d: %s", p, n+1, emojiOf(line))
			}
		}
	}
}

func emojiOf(s string) string {
	var out []string
	for _, r := range s {
		if isEmojiRune(r) {
			out = append(out, strconv.QuoteRune(r))
		}
	}
	return strings.Join(out, " ")
}

// assertNoEmoji walks v (structs, pointers, slices, maps, interfaces: discordgo messages, embeds, components, role
// params) and fails on any string field with an emoji.
func assertNoEmoji(t *testing.T, what string, v any) {
	t.Helper()
	var walk func(path string, x reflect.Value)
	seen := map[uintptr]bool{}
	walk = func(path string, x reflect.Value) {
		switch x.Kind() {
		case reflect.String:
			if s := x.String(); hasEmoji(s) {
				t.Errorf("%s%s has emoji %s: %q", what, path, emojiOf(s), s)
			}
		case reflect.Pointer:
			if x.IsNil() || seen[x.Pointer()] {
				return
			}
			seen[x.Pointer()] = true
			walk(path, x.Elem())
		case reflect.Interface:
			if !x.IsNil() {
				walk(path, x.Elem())
			}
		case reflect.Struct:
			for k := 0; k < x.NumField(); k++ {
				if x.Type().Field(k).IsExported() {
					walk(path+"."+x.Type().Field(k).Name, x.Field(k))
				}
			}
		case reflect.Slice, reflect.Array:
			for k := 0; k < x.Len(); k++ {
				walk(path+"["+strconv.Itoa(k)+"]", x.Index(k))
			}
		case reflect.Map:
			for _, key := range x.MapKeys() {
				walk(path+"["+key.String()+"]", key)
				walk(path+"["+key.String()+"]", x.MapIndex(key))
			}
		}
	}
	walk("", reflect.ValueOf(v))
}

// TestLinkedRoleOldEmojiName: the emoji policy renames the linked role "Linked ✅" a live server already has to
// "Linked" through the API (by its stored id, whether the config says "Linked ✅" or "Linked"), takes over a role of
// either name when the stored id is lost, and never creates a second role.
func TestLinkedRoleOldEmojiName(t *testing.T) {
	b, rd, _, kv := routedBot(t)
	ctx := context.Background()
	setName := func(n string) {
		cfg := *b.cfg()
		cfg.Guilds = append([]GuildConfig(nil), cfg.Guilds...)
		cfg.Guilds[0].LinkedRole = n
		b.cfgp.Store(&cfg)
	}
	rd.set("GET /guilds/main/members/1", `{"user":{"id":"1"},"roles":["r1"]}`)
	for _, configured := range []string{"Linked ✅", "Linked"} {
		// The bot made the role under the old name and kept its id.
		setName(configured)
		kv.m[metaLinkedRole+"main"] = "r1"
		delete(kv.m, metaLinkedName+"main") // from before batch 195
		rd.set("GET /guilds/main/roles", `[{"id":"r1","name":"Linked ✅"},{"id":"x","name":"Linked","permissions":"8"}]`)
		b.giveLinkedRole(ctx, "1")
		out := sentText(rd.take())
		if !strings.Contains(out, `PATCH /api/v9/guilds/main/roles/r1 {"name":"Linked","mentionable":false}`) ||
			strings.Contains(out, "POST ") || strings.Contains(out, "PUT ") {
			t.Fatalf("%s: %s", configured, out)
		}
		assertNoEmoji(t, "role edit", out)
		// Renamed: nothing more to do.
		rd.set("GET /guilds/main/roles", `[{"id":"r1","name":"Linked"}]`)
		b.giveLinkedRole(ctx, "1")
		if out := sentText(rd.take()); strings.Contains(out, "PATCH ") || strings.Contains(out, "POST ") {
			t.Fatalf("%s: %s", configured, out)
		}
		// Stored id lost: the role of the old name is taken over (renamed, id kept), not made twice; one with
		// permissions is never handed to every linked member.
		delete(kv.m, metaLinkedRole+"main")
		rd.set("GET /guilds/main/roles", `[{"id":"adm","name":"Linked ✅","permissions":"8"},{"id":"r1","name":"Linked ✅"}]`)
		b.giveLinkedRole(ctx, "1")
		out = sentText(rd.take())
		if !strings.Contains(out, `PATCH /api/v9/guilds/main/roles/r1 {"name":"Linked","mentionable":false}`) ||
			strings.Contains(out, "POST ") || strings.Contains(out, "/roles/adm") || kv.m[metaLinkedRole+"main"] != "r1" {
			t.Fatalf("%s: %s %v", configured, out, kv.m)
		}
		// Under the new name already: taken over as it is.
		delete(kv.m, metaLinkedRole+"main")
		rd.set("GET /guilds/main/roles", `[{"id":"r1","name":"Linked"}]`)
		b.giveLinkedRole(ctx, "1")
		if out := sentText(rd.take()); strings.Contains(out, "PATCH ") || strings.Contains(out, "POST ") || kv.m[metaLinkedRole+"main"] != "r1" {
			t.Fatalf("%s: %s", configured, out)
		}
	}
	if got := linkedRoleName(GuildConfig{GuildUX: GuildUX{LinkedRole: "Linked ✅"}}); got != "Linked" {
		t.Fatal(got)
	}
}

// Every request any test makes to the fake Discord (fakeDiscord, under every routed variant) is checked as well: role
// and channel names, messages, embeds, buttons, select options, the mod log. Bodies are JSON, or multipart with a
// payload_json part (file parts are skipped). Player-supplied text in tests is plain ASCII, so any emoji is the bot's.
var discordEmoji struct {
	sync.Mutex
	hits []string
}

func noteDiscordEmoji(r *http.Request, body []byte) {
	text := string(body)
	if mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && strings.HasPrefix(mt, "multipart/") {
		text = ""
		mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			if p.FileName() == "" {
				b, _ := io.ReadAll(p)
				text += string(b) + "\n"
			}
		}
	}
	if hasEmoji(text) {
		discordEmoji.Lock()
		discordEmoji.hits = append(discordEmoji.hits, r.Method+" "+r.URL.Path+" "+emojiOf(text)+": "+truncRunes(text, 300))
		discordEmoji.Unlock()
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	discordEmoji.Lock()
	hits := discordEmoji.hits
	discordEmoji.Unlock()
	if len(hits) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: %d requests to Discord carried Unicode emoji (emoji_policy.go):\n  %s\n", len(hits), strings.Join(hits, "\n  "))
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
