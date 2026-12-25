package logging

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/logrusorgru/aurora/v3"
)

// Batch 133: every log entry is one line of limited length, whatever is in its arguments.
const (
	maxArgument = 1024 // bytes of one argument
	maxLine     = 4096 // bytes of all arguments together
)

// line joins the arguments of a log call.
func line(arguments []any) string {
	var b strings.Builder
	skipped := 0
	for _, a := range arguments {
		var t string
		switch v := a.(type) {
		case string:
			t = safeText(v, maxArgument)
		case aurora.Value:
			t = aurora.Colorize(safeText(plain(v.Value()), maxArgument), v.Color()).String()
		default:
			t = safeText(plain(v), maxArgument)
		}
		if b.Len()+len(t) > maxLine {
			skipped++ // the shorter ones after it can still be the ones that matter, such as a profile id
			continue
		}
		b.WriteString(t)
		b.WriteByte(' ')
	}
	if skipped > 0 {
		b.WriteString("...(" + strconv.Itoa(skipped) + " more not logged)")
	}
	return b.String()
}

func plain(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// safeText cuts s to about limit bytes, also after escaping, and escapes line breaks and other control characters. Color sequences stay: the callers
// use them.
func safeText(s string, limit int) string {
	cut, size := "", len(s)
	if len(s) > limit {
		cut = "...(" + strconv.Itoa(size) + " bytes)"
		s = s[:limit]
		for i := 0; i < utf8.UTFMax && len(s) > 0; i++ { // not in the middle of a character
			if r, n := utf8.DecodeLastRuneInString(s); r != utf8.RuneError || n > 1 {
				break
			}
			s = s[:len(s)-1]
		}
	}
	clean := true
	for _, r := range s {
		if unsafeRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s + cut
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if b.Len() > limit { // escaping makes the text longer
			cut = "...(" + strconv.Itoa(size) + " bytes)"
			break
		}
		if n := colorLen(s[i:]); n > 0 {
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if unsafeRune(r) {
			q := strconv.Quote(s[i : i+n])
			b.WriteString(q[1 : len(q)-1])
		} else {
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	if cut != "" && strings.Contains(s, "\x1b[") {
		cut = "\x1b[0m" + cut // the cut may have taken the end of a color
	}
	return b.String() + cut
}

func unsafeRune(r rune) bool {
	return unicode.IsControl(r) || r == utf8.RuneError || r == '\u2028' || r == '\u2029'
}

// colorLen: the length of the color sequence (ESC [ digits and ; m) s starts with, 0 if none.
func colorLen(s string) int {
	if len(s) < 3 || s[0] != 0x1b || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s) && i < 24; i++ {
		switch c := s[i]; {
		case c == 'm':
			return i + 1
		case (c < '0' || c > '9') && c != ';':
			return 0
		}
	}
	return 0
}
