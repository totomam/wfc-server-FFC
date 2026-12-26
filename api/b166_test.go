package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The Japanese notice says the same as the English one: as many entries under each heading, for every setting.
func TestFFCPrivacyJapanese(t *testing.T) {
	old := privacyCountryTotals
	t.Cleanup(func() { privacyCountryTotals = old })
	for _, country := range []bool{false, true} {
		privacyCountryTotals = country
		for _, days := range []int{0, 1, 90, 365} {
			page := ffcPrivacyPage(days)
			if strings.Contains(page, "{{") {
				t.Fatal("placeholder left", country, days)
			}
			en, ja, ok := strings.Cut(page, `<div id="ja" lang="ja">`)
			if !ok {
				t.Fatal("no Japanese half")
			}
			a, b := strings.Split(en, "<h2>"), strings.Split(ja, "<h2>")
			if len(a) != len(b) {
				t.Fatal("headings", len(a), len(b))
			}
			for i := range a {
				if x, y := strings.Count(a[i], "<li>"), strings.Count(b[i], "<li>"); x != y {
					t.Errorf("part %d: %d English entries, %d Japanese (country %v)", i, x, y, country)
				}
			}
		}
	}
	for days, want := range map[int]string{0: "現在、自動では消去していません", 1: "1 日後に消去します", 90: "90 日後に消去します", 365: "1 年後に消去します"} {
		if !strings.Contains(ffcPrivacyPage(days), want) {
			t.Error(days, "days: no", want)
		}
	}
}

// Screen readers announce a status line only when its text changes: it starts empty and is never hidden.
func TestFFCErrorsStatusLine(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleFFCErrorsPage(rec, httptest.NewRequest("GET", "/ffc/errors", nil))
	if !strings.Contains(rec.Body.String(), `<p id="none" class="mut" role="status"></p>`) || !strings.Contains(rec.Body.String(), "none.textContent=t") {
		t.Error("status line")
	}
}
