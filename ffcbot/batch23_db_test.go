package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// Batch 23 database tests (FFCBOT_TEST_PG): the one-time seed, long names to short ones, /tierlist and /mod tier-set
// with either name, and the mods' tier-list image (fake CDN): limits, storage, the post, remove, the mod gate and the
// mod-log fan-out.

func clearSeed(t *testing.T, s *Store) {
	t.Helper()
	clearTiers(t, s)
	del := func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM meta WHERE key = $1", tierSeedMeta) }
	del()
	t.Cleanup(del)
}

func clearTierImage(t *testing.T, s *Store) {
	t.Helper()
	del := func() { _, _ = s.pool.Exec(context.Background(), "DELETE FROM tier_list_image") }
	del()
	t.Cleanup(del)
}

func TestBatch23SeedPostgres(t *testing.T) {
	_, _, _, s := dbBot(t)
	clearSeed(t, s)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	// A mod's entry before the seed (typed in other capitals) is kept as it is.
	if _, err := s.SetVivoTier(ctx, VivoTier{Name: "t-rex", Tier: "S", Note: "mod", UpdatedBy: "41", UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	n, seeded, err := s.SeedVivoTiers(ctx, roster, at)
	if err != nil || !seeded || n != len(roster.List)-1 {
		t.Fatal(n, seeded, err)
	}
	if v, _, _ := s.VivoTierByName(ctx, "T-Rex"); v.Tier != "S" || v.Note != "mod" || v.UpdatedBy != "41" {
		t.Fatal(v)
	}
	if v, _, _ := s.VivoTierByName(ctx, "Krypto"); v.Tier != "D*" || v.UpdatedBy != tierSeedBy || !v.UpdatedAt.Equal(at) {
		t.Fatal(v)
	}
	if v, _, _ := s.VivoTierByName(ctx, "T-Rex Lord"); v.Tier != "A" {
		t.Fatal(v)
	}
	if rows, _ := s.VivoTiers(ctx); len(rows) != 204 {
		t.Fatal(len(rows))
	}
	// Never again: a mod's change and a removal survive the next start.
	_, _ = s.SetVivoTier(ctx, VivoTier{Name: "Krypto", Tier: "B", UpdatedBy: "42", UpdatedAt: at})
	_, _, _ = s.RemoveVivoTier(ctx, "Aeros")
	if n, seeded, err := s.SeedVivoTiers(ctx, roster, at.Add(time.Hour)); err != nil || seeded || n != 0 {
		t.Fatal(n, seeded, err)
	}
	if v, _, _ := s.VivoTierByName(ctx, "Krypto"); v.Tier != "B" || v.UpdatedBy != "42" {
		t.Fatal(v)
	}
	if _, ok, _ := s.VivoTierByName(ctx, "Aeros"); ok {
		t.Fatal("a removed vivosaur came back")
	}
	if v, _ := s.Meta(ctx, tierSeedMeta); v != "2026-12-13T10:00:00Z" {
		t.Fatal(v)
	}
	// The schema runs again without harm.
	if _, err := s.pool.Exec(ctx, schema23); err != nil {
		t.Fatal(err)
	}
}

func TestBatch23NormalisePostgres(t *testing.T) {
	b, _, _, s := dbBot(t)
	clearSeed(t, s)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, v := range []VivoTier{
		{Name: "Tyrannosaurus", Tier: "C", UpdatedBy: "41", UpdatedAt: at},                // older than the short-name row: dropped
		{Name: "T-Rex", Tier: "A", UpdatedBy: "42", UpdatedAt: at.Add(time.Hour)},         // kept
		{Name: "Spinosaurus", Tier: "S", Note: "long", UpdatedBy: "43", UpdatedAt: at},    // renamed to Spino
		{Name: "Aerosteon", Tier: "B", UpdatedBy: "44", UpdatedAt: at.Add(2 * time.Hour)}, // newer than the short-name row: wins
		{Name: "aeros", Tier: "D", UpdatedBy: "45", UpdatedAt: at},                        // dropped
		{Name: "krypto", Tier: "D*", UpdatedBy: "46", UpdatedAt: at},                      // capitals fixed
		{Name: "Tyranosaurus", Tier: "E", UpdatedBy: "47", UpdatedAt: at},                 // not in the roster: untouched
	} {
		if _, err := s.SetVivoTier(ctx, v); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.NormaliseVivoTiers(ctx, roster)
	if err != nil || n != 5 {
		t.Fatal(n, err)
	}
	rows, _ := s.VivoTiers(ctx)
	got := map[string]string{}
	for _, r := range rows {
		got[r.Name] = r.Tier + "/" + r.UpdatedBy + "/" + r.Note
	}
	want := map[string]string{"T-Rex": "A/42/", "Spino": "S/43/long", "Aeros": "B/44/", "Krypto": "D*/46/", "Tyranosaurus": "E/47/"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatal(got)
		}
	}
	// Idempotent.
	if n, err := s.NormaliseVivoTiers(ctx, roster); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	// At start: normalise, then seed the rest (the mods' rows stay).
	b.now = func() time.Time { return at }
	b.prepareTierList(ctx)
	if rows, _ := s.VivoTiers(ctx); len(rows) != 205 { // 204 + the typo
		t.Fatal(len(rows))
	}
	if v, _, _ := s.VivoTierByName(ctx, "Spino"); v.Tier != "S" || v.UpdatedBy != "43" {
		t.Fatal(v)
	}
}

// /vivo (batch 25; was /tierlist vivosaur:) and /mod tier-set|tier-remove take the short or the long name; the list is
// keyed by the short name.
func TestBatch23NamesPostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	clearSeed(t, s)
	clearTierImage(t, s)
	b.cool.Reset()
	ctx := context.Background()
	mod := member(testMod, testModRole)
	if _, _, err := s.SeedVivoTiers(ctx, roster, time.Now()); err != nil {
		t.Fatal(err)
	}
	// One vivosaur by its long name (batch 25: its /vivo card, with the tier from the list).
	b.onInteraction(b.s, slash(testMain, member("1"), "vivo", strOpt("name", "tyrannosaurus lord")))
	out := g.out21()
	if !strings.Contains(out, `"title":"#1 T-Rex Lord (Tyrannosaurus Lord)"`) || !strings.Contains(out, `"description":"**A** tier · Fire · Close-Range`) ||
		!strings.Contains(out, vivoCredit) || strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// A mod sets one by its long name: stored under the short name; the reply and the logs show both names.
	b.onInteraction(b.s, slash(testOff, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "Kryptops"), strOpt("tier", "d*"),
		strOpt("note", "Infection not counted"))))
	calls, out := g.take21()
	logs := modLogs22(t, calls)
	if len(logs[testModLog]) != 1 || len(logs["offlog"]) != 1 || !strings.Contains(logs["offlog"][0], `moved **Krypto** to tier **D\\*** on the tier list`) ||
		strings.Contains(logs["offlog"][0], tierNotInGame) {
		t.Fatal(sentText(calls))
	}
	if !strings.Contains(out, `Saved: **Krypto** (Kryptops) · #105 is tier **D\\***`) {
		t.Fatal(out)
	}
	if rows, _ := s.VivoTiers(ctx); len(rows) != 204 {
		t.Fatal("a second row for the long name", len(rows))
	}
	if v, _, _ := s.VivoTierByName(ctx, "Krypto"); v.Note != "Infection not counted" || v.UpdatedBy != testMod {
		t.Fatal(v)
	}
	// A name that isn't in the game's list is still saved, and flagged for the mod.
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-set", strOpt("vivosaur", "Tyranosaurus"), strOpt("tier", "E"))))
	calls, out = g.take21()
	if !strings.Contains(out, "Saved: **Tyranosaurus** is tier **E**. It's not in the game's list: check the spelling") {
		t.Fatal(out)
	}
	if logs := modLogs22(t, calls); len(logs["offlog"]) != 1 || !strings.Contains(logs["offlog"][0], "(not in the game's list)") {
		t.Fatal(logs)
	}
	if _, ok, _ := s.VivoTierByName(ctx, "Tyranosaurus"); !ok {
		t.Fatal("typo not saved")
	}
	// Remove by the long name.
	b.onInteraction(b.s, slash(testMain, mod, "mod", subOpt("tier-remove", strOpt("vivosaur", "SPINOSAURUS"))))
	if out := g.out21(); !strings.Contains(out, "Removed **Spino** (Spinosaurus) · #34 from the tier list.") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, slash(testMain, member("2"), "vivo", strOpt("name", "spinosaurus")))
	if out := g.out21(); !strings.Contains(out, `"title":"#34 Spino (Spinosaurus)"`) || !strings.Contains(out, `"description":"Not on the tier list · Water`) {
		t.Fatal(out)
	}
	// Autocomplete by either name; the value is the short name.
	b.onInteraction(b.s, autocomplete22(testMain, member("1"), "vivo", focused(strOpt("name", "tyranno"))))
	cs := choicesOf(t, g.calls21())
	if len(cs) != 4 || cs[0] != [2]string{"T-Rex (Tyrannosaurus) · #1 · A tier", "T-Rex"} || cs[1][1] != "T-Rex Lord" ||
		cs[2][1] != "Z-Rex" || cs[3] != [2]string{"B-Rex (Boney Tyrannosaurus) · #151 · E tier", "B-Rex"} { // prefix matches first; batch 25: roster order
		t.Fatal(cs)
	}
	b.onInteraction(b.s, autocomplete22(testMain, member("1"), "vivo", focused(strOpt("name", "krypto"))))
	if cs := choicesOf(t, g.calls21()); len(cs) != 1 || cs[0] != [2]string{"Krypto (Kryptops) · #105 · D* tier", "Krypto"} {
		t.Fatal(cs)
	}
	// tier-set also offers the roster entries the mods removed (Spino), and the old config names.
	cfg := *b.cfg()
	cfg.VivosaurNames = []string{"Spinosaurus", "Mega Ptera"}
	b.cfgp.Store(&cfg)
	b.onInteraction(b.s, autocomplete22(testMain, mod, "mod", subOpt("tier-set", focused(strOpt("vivosaur", "spinosaurus")))))
	if cs := choicesOf(t, g.calls21()); len(cs) != 2 || cs[0] != [2]string{"Spino (Spinosaurus) · #34", "Spino"} || cs[1][1] != "Despino" {
		t.Fatal(cs)
	}
	b.onInteraction(b.s, autocomplete22(testMain, mod, "mod", subOpt("tier-set", focused(strOpt("vivosaur", "mega p")))))
	if cs := choicesOf(t, g.calls21()); len(cs) != 1 || cs[0] != [2]string{"Mega Ptera", "Mega Ptera"} {
		t.Fatal(cs)
	}
	// The whole seeded list is never printed as text (owner: "just use the image"): no image, one private line.
	b.onInteraction(b.s, slash(testMain, member("3"), "tierlist"))
	out = g.out21()
	if !strings.Contains(out, `"content":"No tier list image yet. Mods: `+"`/mod tier-image`"+`."`) || !strings.Contains(out, `"flags":64`) ||
		strings.Contains(out, "Nigo") || strings.Contains(out, `"embeds":[`) {
		t.Fatal(out)
	}
	noDMs(t, g.calls21())
}

// fakeCDN serves the attachment bytes (and records what was fetched).
type fakeCDN struct {
	mu     sync.Mutex
	body   []byte
	status int
	got    []string
}

func (f *fakeCDN) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, r.URL.String())
	st := f.status
	if st == 0 {
		st = 200
	}
	return &http.Response{StatusCode: st, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(f.body)), Request: r}, nil
}

func (f *fakeCDN) fetched() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.got)
	f.got = nil
	return n
}

// tierImageCmd: /mod tier-image with an attachment (resolved data, as Discord sends it) and/or remove.
func tierImageCmd(guild string, m *discordgo.Member, att *discordgo.MessageAttachment, remove bool) *discordgo.InteractionCreate {
	var opts []*discordgo.ApplicationCommandInteractionDataOption
	if att != nil {
		opts = append(opts, &discordgo.ApplicationCommandInteractionDataOption{Name: "image", Type: discordgo.ApplicationCommandOptionAttachment, Value: att.ID})
	}
	if remove {
		opts = append(opts, &discordgo.ApplicationCommandInteractionDataOption{Name: "remove", Type: discordgo.ApplicationCommandOptionBoolean, Value: true})
	}
	i := slash(guild, m, "mod", subOpt("tier-image", opts...))
	if att != nil {
		d := i.Data.(discordgo.ApplicationCommandInteractionData)
		d.Resolved = &discordgo.ApplicationCommandInteractionDataResolved{Attachments: map[string]*discordgo.MessageAttachment{att.ID: att}}
		i.Data = d
	}
	return i
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBatch23TierImagePostgres(t *testing.T) {
	b, g, _, s := b21Bot(t)
	clearSeed(t, s)
	clearTierImage(t, s)
	b.cool.Reset()
	ctx := context.Background()
	cdn := &fakeCDN{body: pngBytes(t)}
	b.cdn = &http.Client{Transport: cdn}
	mod := member(testMod, testModRole)
	att := func(ct string, size int) *discordgo.MessageAttachment {
		return &discordgo.MessageAttachment{ID: "900", Filename: "tiers.png", URL: "https://cdn.discordapp.com/ephemeral-attachments/1/900/tiers.png",
			ContentType: ct, Size: size}
	}

	// No image: /tierlist is one private line (no text list).
	b.onInteraction(b.s, slash(testMain, member("1"), "tierlist"))
	if out := g.out21(); !strings.Contains(out, tierNoImage) || !strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	// The mod gate: a member is refused in either server; nothing downloaded or stored.
	for _, gid := range []string{testMain, testOff} {
		b.onInteraction(b.s, tierImageCmd(gid, member("1"), att("image/png", 100), false))
		if out := g.out21(); !strings.Contains(out, "Only members with the") {
			t.Fatal(out)
		}
	}
	if cdn.fetched() != 0 {
		t.Fatal("downloaded for a member")
	}
	// Limits: the declared size and type, before any download.
	for _, c := range []struct {
		a    *discordgo.MessageAttachment
		want string
	}{
		{att("image/png", tierImageMax+1), "The limit is 8 MB."},
		{att("image/svg+xml", 100), "That isn't a PNG, JPEG, WEBP or GIF image."},
		{att("video/mp4", 100), "That isn't a PNG, JPEG, WEBP or GIF image."},
		{&discordgo.MessageAttachment{ID: "901", URL: "https://example.com/x.png", ContentType: "image/png", Size: 10}, "Couldn't read that attachment"},
	} {
		b.onInteraction(b.s, tierImageCmd(testMain, mod, c.a, false))
		if out := g.out21(); !strings.Contains(out, c.want) || !strings.Contains(out, `"flags":64`) {
			t.Fatal(c.want, out)
		}
	}
	if cdn.fetched() != 0 {
		t.Fatal("downloaded a refused file")
	}
	// Neither or both options.
	b.onInteraction(b.s, tierImageCmd(testMain, mod, nil, false))
	if out := g.out21(); !strings.Contains(out, "Attach the tier-list image") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, tierImageCmd(testMain, mod, att("image/png", 100), true))
	if out := g.out21(); !strings.Contains(out, "Choose one") {
		t.Fatal(out)
	}
	// The bytes decide: a file that says PNG but isn't, one bigger than declared, a CDN error.
	for _, c := range []struct {
		body   []byte
		status int
		want   string
	}{
		{[]byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), 200, "That isn't a PNG, JPEG, WEBP or GIF image."},
		{append(pngBytes(t), make([]byte, tierImageMax)...), 200, "over 8 MB"},
		{nil, 404, "Couldn't download that image from Discord"},
	} {
		cdn.body, cdn.status = c.body, c.status
		b.onInteraction(b.s, tierImageCmd(testMain, mod, att("image/png", 100), false))
		calls, out := g.take21()
		if !strings.Contains(out, c.want) || len(callsTo(calls, "POST", "/channels/"+testModLog+"/messages")) != 0 {
			t.Fatal(c.want, out)
		}
		if cdn.fetched() != 1 {
			t.Fatal("not downloaded")
		}
	}
	if has, _ := s.HasTierImage(ctx); has {
		t.Fatal("stored a refused file")
	}
	// A PNG from a mod of the other server: downloaded, stored, every mod log (no pings), a private reply.
	data := pngBytes(t)
	cdn.body, cdn.status = data, 200
	b.onInteraction(b.s, tierImageCmd(testOff, mod, att("image/png", len(data)), false))
	calls, out := g.take21()
	if !strings.Contains(out, `"type":5`) || !strings.Contains(out, `"flags":64`) || !strings.Contains(out, "Saved the tier-list image (PNG, 1 KB)") {
		t.Fatal(out)
	}
	logs := modLogs22(t, calls)
	if len(logs[testModLog]) != 1 || len(logs["offlog"]) != 1 ||
		!strings.Contains(logs[testModLog][0], "<@"+testMod+"> set the tier-list image (PNG, 1 KB) (in **Offshoot**)") {
		t.Fatal(sentText(calls))
	}
	img, ok, err := s.TierImageNow(ctx)
	if err != nil || !ok || !bytes.Equal(img.Data, data) || img.ContentType != "image/png" || img.UploadedBy != testMod {
		t.Fatal(ok, err, img.ContentType, img.UploadedBy)
	}
	// /tierlist posts it publicly as a file in an embed, with the caption and the credit; the cooldown still holds.
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "tierlist"))
	calls, out = g.take21()
	if !strings.Contains(out, `"type":5`) || strings.Contains(out, `"flags":64`) {
		t.Fatal(out)
	}
	edits := callsTo(calls, "PATCH", "/webhooks/app/tok/messages/@original")
	if len(edits) != 1 {
		t.Fatal(out)
	}
	body := edits[0].Body
	for _, want := range []string{`"url":"attachment://tierlist.png"`, "Community tier list · `/vivo` for one vivosaur",
		tierCredit, `filename="tierlist.png"`, `"parse":[]`} {
		if !strings.Contains(body, want) {
			t.Fatal(want, body)
		}
	}
	if !bytes.Contains([]byte(body), data) {
		t.Fatal("the image bytes are not in the upload")
	}
	b.onInteraction(b.s, slash(testMain, member("1"), "tierlist"))
	if out := g.out21(); !strings.Contains(out, "You just used /tierlist") {
		t.Fatal(out)
	}
	// One vivosaur: its /vivo card (batch 25), with the tier.
	_, _ = s.SetVivoTier(ctx, VivoTier{Name: "Krypto", Tier: "D*", UpdatedAt: time.Now()})
	b.onInteraction(b.s, slash(testMain, member("2"), "vivo", strOpt("name", "Kryptops")))
	if out := g.out21(); !strings.Contains(out, `"title":"#105 Krypto (Kryptops)"`) || !strings.Contains(out, `"description":"**D\\*** tier`) || strings.Contains(out, "attachment://tierlist") {
		t.Fatal(out)
	}
	// A new upload replaces it (only the latest is kept): a GIF.
	gif := []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	cdn.body = gif
	b.onInteraction(b.s, tierImageCmd(testMain, mod, att("", len(gif)), false))
	if out := g.out21(); !strings.Contains(out, "Saved the tier-list image (GIF") {
		t.Fatal(out)
	}
	var n int
	_ = s.pool.QueryRow(ctx, "SELECT count(*) FROM tier_list_image").Scan(&n)
	if img, _, _ := s.TierImageNow(ctx); n != 1 || img.ContentType != "image/gif" {
		t.Fatal(n, img.ContentType)
	}
	b.onInteraction(b.s, slash(testMain, member("3"), "tierlist"))
	if out := g.out21(); !strings.Contains(out, "attachment://tierlist.gif") {
		t.Fatal(out)
	}
	// The uploader follows a transfer.
	if err := s.RewriteMember(ctx, testMod, "4343", false); err != nil {
		t.Fatal(err)
	}
	if img, _, _ := s.TierImageNow(ctx); img.UploadedBy != "4343" {
		t.Fatal(img.UploadedBy)
	}
	// Remove: every mod log; /tierlist says there is no image; a second remove says there is none; members can't remove.
	b.onInteraction(b.s, tierImageCmd(testMain, member("1"), nil, true))
	if out := g.out21(); !strings.Contains(out, "Only members with the") {
		t.Fatal(out)
	}
	b.onInteraction(b.s, tierImageCmd(testMain, mod, nil, true))
	calls, out = g.take21()
	if logs := modLogs22(t, calls); len(logs["offlog"]) != 1 || !strings.Contains(logs["offlog"][0], "removed the tier-list image (in **FFC Main**)") ||
		!strings.Contains(out, "Removed the tier-list image.") {
		t.Fatal(sentText(calls))
	}
	b.onInteraction(b.s, tierImageCmd(testMain, mod, nil, true))
	if out := g.out21(); !strings.Contains(out, "There is no tier-list image.") {
		t.Fatal(out)
	}
	b.cool.Reset()
	b.onInteraction(b.s, slash(testMain, member("1"), "tierlist"))
	if out := g.out21(); !strings.Contains(out, tierNoImage) || !strings.Contains(out, `"flags":64`) || strings.Contains(out, "Krypto") ||
		strings.Contains(out, "attachment://") {
		t.Fatal(out)
	}
	noDMs(t, g.calls21())
	if _, err := s.pool.Exec(ctx, schema23); err != nil {
		t.Fatal(err)
	}
}
