package nas

import (
	"testing"
	"wwfc/ffccollect"
)

func TestDownloadKind(t *testing.T) {
	for name, want := range map[string]string{"1": ffccollect.KindBonus, "64": ffccollect.KindBonus, "65": ffccollect.KindNews,
		"97": ffccollect.KindNews, "99": ffccollect.KindNews, "165": ffccollect.KindMail, "180": ffccollect.KindMail,
		"181": ffccollect.KindBonus, "x": ffccollect.KindBonus} {
		if got := downloadKind(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
