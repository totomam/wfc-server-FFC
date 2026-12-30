package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"wwfc/common"
)

func crossCode(t *testing.T, code string) (int, map[string]string) {
	t.Helper()
	w := httptest.NewRecorder()
	HandleFFCCrossCode(w, httptest.NewRequest("GET", "/api/ffc/crosscode?code="+url.QueryEscape(code), nil))
	out := map[string]string{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%q: %v %s", code, err, w.Body)
	}
	return w.Code, out
}

// The converted code is the same profile on the other version, there and back; anything else is refused, and while
// cross-region play is off nobody gets a code.
func TestCrossCode(t *testing.T) {
	old := crossRegionOpen
	defer func() { crossRegionOpen = old }()
	crossRegionOpen = func() bool { return true }

	both := 0
	for pid := uint32(900000000); pid < 900002000; pid++ {
		us, jp := common.CalcFriendCodeString(pid, "VDEE"), common.CalcFriendCodeString(pid, "VDEJ")
		if us == jp {
			both++
			if c, ok := ffcOtherVersionCode(us); !ok || c.From != "both" || c.Code != us {
				t.Fatalf("%d: %+v %v", pid, c, ok)
			}
			continue
		}
		if c, ok := ffcOtherVersionCode(us); !ok || c.Code != jp || c.From != "us" {
			t.Fatalf("%d US: %+v %v", pid, c, ok)
		}
		if c, ok := ffcOtherVersionCode(jp); !ok || c.Code != us || c.From != "jp" {
			t.Fatalf("%d JP: %+v %v", pid, c, ok)
		}
	}
	if both == 0 || both > 60 {
		t.Fatalf("%d of 2000 codes fit both versions, about 16 expected", both)
	}

	us := common.CalcFriendCodeString(900000001, "VDEE")
	if code, d := crossCode(t, strings.ReplaceAll(us, "-", " ")); code != 200 || d["code"] != common.CalcFriendCodeString(900000001, "VDEJ") {
		t.Fatalf("%d %v", code, d)
	}
	for _, bad := range []string{"", "123", "abc", us + "1", "000000000000", "<script>"} {
		if code, d := crossCode(t, bad); code != http.StatusBadRequest || d["error"] != "invalid_friend_code" {
			t.Fatalf("%q: %d %v", bad, code, d)
		}
	}
	crossRegionOpen = func() bool { return false }
	if code, d := crossCode(t, us); code != http.StatusServiceUnavailable || d["error"] != "cross_region_off" || d["code"] != "" {
		t.Fatalf("switched off: %d %v", code, d)
	}
}

func TestCrossplayPage(t *testing.T) {
	w := httptest.NewRecorder()
	HandleFFCCrossplayPage(w, httptest.NewRequest("GET", "/ffc/crossplay", nil))
	b := w.Body.String()
	for _, want := range []string{`id="en"`, `id="ja"`, "066.042.113.101", `href="/ffc/restore_fc"`, "ともだちコード", "DSソフト用設定", "「DNS自動取得」を「しない」", "「プライマリDNS」と「セカンダリDNS」", "「DNS自動取得」が「しない」", "「接続先1」～「接続先3」", "「接続先4」～「接続先6」", "インターネット接続設定", "melonAP",
		"20100・20110・23502", "80430・86420", "the big button, not Nintendo DS Connections", "80430, 86420", "Both games can get Bonus Data", "Both games share one Team Plaza", "みんなのチームひろば", "「つうしん」→「Wi-Fi せってい」", "Friend has the same game as you?", "同じバージョンの友だちには", `href="/ffc/restore_fc#ja"`, "ついかデータ", "Source code (AGPL-3.0)", ownerContactName} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q", want)
		}
	}
	if w.Code != 200 || strings.Contains(b, "{{") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if strings.Count(b, "<details>") != strings.Count(b, "</details>") || strings.Count(b, "<details>") != 20 {
		t.Errorf("%d foldouts", strings.Count(b, "<details>"))
	}
	en, ja, ok := strings.Cut(b[strings.Index(b, `id="en" lang`):strings.LastIndex(b, "<script>")], `id="ja" lang`)
	for _, tag := range []string{"<h2>", "<details>", "<li>", "<p>"} {
		if e, j := strings.Count(en, tag), strings.Count(ja, tag); !ok || e == 0 || e != j {
			t.Errorf("%s: %d in English, %d in Japanese", tag, e, j)
		}
	}
	w = httptest.NewRecorder()
	HandleFFCJapanRedirect(w, httptest.NewRequest("GET", "/ffc/jp", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/ffc/crossplay#ja" {
		t.Errorf("/ffc/jp: %d %v", w.Code, w.Header())
	}
}
