package sake

import "strings"

// Batch 143: the two games' fonts differ, and a character a font lacks is left out on the screen. Before a name goes to the other
// game, such characters are replaced by what that game can show (decomp, tested in both games 2026-12-25).

const (
	latinFrom = "ÀÁÂÃÄÅÇÈÉÊËÌÍÎÏÑÒÓÔÕÖØÙÚÛÜÝàáâãäåçèéêëìíîïñòóôõöøùúûüýÿ"
	latinTo   = "AAAAAACEEEEIIIINOOOOOOUUUUYaaaaaaceeeeiiiinoooooouuuuyy"

	// Half-width katakana U+FF61 to U+FF9F in order, and those that take a voiced (ﾞ) or half-voiced (ﾟ) mark.
	kanaFull       = "。「」、・ヲァィゥェォャュョッーアイウエオカキクケコサシスセソタチツテトナニヌネノハヒフヘホマミムメモヤユヨラリルレロワン゛゜"
	kanaVoiced     = "ウヴカガキギクグケゲコゴサザシジスズセゼソゾタダチヂツヅテデトドハバヒビフブヘベホボ"
	kanaHalfVoiced = "ハパヒピフプヘペホポ"
)

var (
	latinPlain = func() map[rune]rune {
		m, to := map[rune]rune{}, []rune(latinTo)
		for i, r := range []rune(latinFrom) {
			m[r] = to[i]
		}
		return m
	}()
	kanaWide   = []rune(kanaFull)
	kanaMarked = map[rune]map[rune]rune{0xff9e: runePairs(kanaVoiced), 0xff9f: runePairs(kanaHalfVoiced)}
)

func runePairs(s string) map[rune]rune {
	m, r := map[rune]rune{}, []rune(s)
	for i := 0; i+1 < len(r); i += 2 {
		m[r[i]] = r[i+1]
	}
	return m
}

// textForOtherGame turns a name of one game into characters the other one shows: toJapanese is the direction.
func textForOtherGame(s string, toJapanese bool) string {
	var out []rune
	for _, r := range s {
		if marked := kanaMarked[r]; marked != nil && len(out) > 0 && marked[out[len(out)-1]] != 0 {
			out[len(out)-1] = marked[out[len(out)-1]]
			continue
		}
		if r >= 0xff61 && r <= 0xff9f {
			r = kanaWide[r-0xff61]
		}
		if plain, ok := latinPlain[r]; ok {
			r = plain
		}
		if toJapanese {
			switch r {
			case '@':
				r = '＠'
			case '\\':
				r = '/'
			case '~':
				r = '-'
			}
		} else {
			if r >= 0xff01 && r <= 0xff5e {
				r -= 0xfee0
			}
			switch {
			case r == '@':
				r = 'a'
			case r == 0x3000: // the wide space
				r = ' '
			case strings.ContainsRune("丘刀柳皮継複角℃", r):
				r = '?'
			}
		}
		if !shownByBoth(r) && !(toJapanese && r >= 0xff01 && r <= 0xff5e) {
			r = '?'
		}
		out = append(out, r)
	}
	return string(out)
}

// shownByBoth: ASCII, signs, kana and kanji. A rare one of them may still be missing from a font.
func shownByBoth(r rune) bool {
	return r >= 0x20 && r < 0x7f || r >= 0x2010 && r <= 0x27bf || r >= 0x3000 && r <= 0x30ff || r >= 0x4e00 && r <= 0x9fff
}
