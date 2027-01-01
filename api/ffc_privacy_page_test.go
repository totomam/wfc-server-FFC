package api

import (
	"regexp"
	"strings"
	"testing"
	"wwfc/ffcmatch"
)

func setPrivacy(t *testing.T, email string, country bool) {
	oldMail, oldCountry, oldName := privacyEmail, privacyCountryTotals, ownerContactName
	t.Cleanup(func() { privacyEmail, privacyCountryTotals, ownerContactName = oldMail, oldCountry, oldName })
	privacyEmail, privacyCountryTotals, ownerContactName = email, country, "@someone"
}

// Both languages have the same parts, for every setting, and every link in the page leads somewhere.
func TestPrivacyLanguages(t *testing.T) {
	for _, country := range []bool{false, true} {
		for _, mail := range []string{"", "privacy@example.com"} {
			setPrivacy(t, mail, country)
			for _, days := range []int{0, 1, 90, 365} {
				page := ffcPrivacyPage(days)
				if strings.Contains(page, "{{") || strings.Contains(page, "@someone") {
					t.Fatal("placeholder or @ left", country, mail, days)
				}
				en, ja, ok := strings.Cut(page, `<div id="ja" lang="ja">`)
				if !ok {
					t.Fatal("no Japanese half")
				}
				a, b := strings.Split(en, "<h2 "), strings.Split(ja, "<h2 ")
				if len(a) != 13 || len(b) != 13 {
					t.Fatal("sections", len(a), len(b))
				}
				for i := range a {
					for _, tag := range []string{"<li>", `<div class="item">`, "<h3>", "<b>", "mailto:"} {
						x, y := strings.Count(a[i], tag), strings.Count(b[i], tag)
						if i == 0 && tag == "<b>" {
							continue // the title part
						}
						if x != y {
							t.Errorf("section %d: %s %d in English, %d in Japanese (country %v, mail %q, %d days)", i, tag, x, y, country, mail, days)
						}
					}
				}
				for _, m := range regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(page, -1) {
					if strings.Count(page, `id="`+m[1]+`"`) != 1 {
						t.Error("no target for", m[1])
					}
				}
			}
		}
	}
}

// What a policy has to say, and the live settings in it.
func TestPrivacyContents(t *testing.T) {
	setPrivacy(t, "privacy@example.com", true)
	p := ffcPrivacyPage(365)
	for _, want := range []string{"Last updated", "responsible for your data", `href="mailto:privacy@example.com"`, "message me", "Legitimate interest", "complain to your data protection authority",
		"under 13", "within 30 days", "Vultr", "GitHub", "Anthropic", "United States", "no cookies", "never sell your data", "No IP address is kept longer than 1 year", "2 years", "2 年",
		"up to 30 days", "13 歳未満", "Japan: 5 logins"} {
		if !strings.Contains(p, want) {
			t.Errorf("%q is missing", want)
		}
	}
	if p := ffcPrivacyPage(90); !strings.Contains(p, "longer than 90 days") || strings.Contains(p, "1 year after") || !strings.Contains(p, "90 日") {
		t.Error("90 days")
	}
	if p := ffcPrivacyPage(0); !strings.Contains(p, "not deleted automatically at the moment") || strings.Contains(p, "No IP address is kept longer") || strings.Contains(p, " 0 days") || strings.Contains(p, " 0 日") {
		t.Error("purge off")
	}
	setPrivacy(t, "", false)
	if p := ffcPrivacyPage(365); strings.Contains(p, "mailto:") || strings.Contains(p, "Country totals") || !strings.Contains(p, "message me (<b>someone</b>)") {
		t.Error("no address, no country totals")
	}
}

// Batch 203: the bot's level for a player is in the policy only while the ladder is on.
func TestPrivacyLadder(t *testing.T) {
	setPrivacy(t, "", false)
	off := ffcPrivacyPage(365)
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotLadder: true})
	t.Cleanup(func() { ffcmatch.SetConfigForTest(ffcmatch.Default) })
	on := ffcPrivacyPage(365)
	if strings.Contains(off, "you have reached") || strings.Contains(off, "Version 5") || strings.Contains(off, "{{") {
		t.Error("in the policy while off")
	}
	if strings.Count(on, "the level (1 to 20) you have reached") != 1 || strings.Count(on, "Version 5") != 2 || strings.Count(on, "第 5 版") != 2 || !strings.Contains(on, "到達したレベル（1") || strings.Contains(on, "{{") {
		t.Error("missing while on")
	}
	ffcmatch.SetConfigForTest(ffcmatch.Config{BattleBotLadder: true, BattleBotLadderTiers: true}) // batch 204
	tiers := ffcPrivacyPage(365)
	if strings.Count(tiers, "the level (1 to 20) you have reached against it in each tier") != 1 || strings.Count(tiers, "Version 6") != 2 || strings.Count(tiers, "第 6 版") != 2 ||
		strings.Count(tiers, "Version 5") != 1 || !strings.Contains(tiers, "ランク帯ごとに到達したレベル（1") || strings.Contains(tiers, "{{") {
		t.Error("the levels for each tier are missing")
	}
}
