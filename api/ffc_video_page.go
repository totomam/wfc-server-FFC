package api

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"wwfc/replayvideo"
)

// The page of a replay video, English first, then Japanese. No scripts: while the video is not ready the page asks again by itself.

const videoCSS = `:root{--bg:#fff;--fg:#1b1b1b;--mut:#5f5f5f;--line:#ddd;--acc:#2a7a3b;--onacc:#fff}
@media (prefers-color-scheme:dark){:root{--bg:#16181c;--fg:#eee;--mut:#a3a3a3;--line:#333;--acc:#5fc46f;--onacc:#10240f}}
body{margin:0 auto;padding:16px;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,sans-serif;max-width:640px}
h1{font-size:21px;margin:0 0 4px;overflow-wrap:anywhere}h2{font-size:17px;margin:24px 0 8px}p{margin:0 0 10px}a{color:var(--acc)}.mut{color:var(--mut);font-size:14px}
video{display:block;width:100%;max-height:80vh;background:#000;border-radius:8px}
a.dl{display:inline-block;margin:10px 0;padding:10px 16px;border-radius:8px;background:var(--acc);color:var(--onacc);text-decoration:none;font-weight:600}
div[lang=ja]{margin-top:32px;border-top:1px solid var(--line);padding-top:16px}`

func videoHead(title, more string) string {
	return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex,nofollow">` + more + `
<title>` + title + `</title><style>` + videoCSS + `</style></head><body>
`
}

var videoGonePage = videoHead("Video not found", "") + `<h1>Video not found</h1>
<p>Videos are deleted after a few days to make room. Players can ask for a new one with <code>/video</code> in Discord.</p>
<div lang="ja"><p>動画が見つかりません。動画は数日後に削除されます。Discord の <code>/video</code> で、もう一度依頼できます。</p></div>
</body></html>
`

var videoVersionNames = map[string][2]string{
	"nogaps": {"Only the action", "行動だけ"},
	"gaps":   {"As it was played, with the time to think", "考えている時間も入れた、実際の長さ"},
}

func videoPage(j replayvideo.Job, ahead int) string {
	who := html.EscapeString(videoName(j.Names[0]) + " vs " + videoName(j.Names[1]))
	when := j.Started.UTC()
	head := fmt.Sprintf("<h1>%s</h1>\n<p class=\"mut\">Fossil Fighters: Champions &middot; %s</p>\n", who, when.Format("January 2, 2006, 15:04 UTC"))
	var b strings.Builder
	switch j.State {
	case replayvideo.Ready:
		b.WriteString(videoHead(who, "") + head)
		if j.View == 0 || j.View == 1 {
			n := html.EscapeString(videoName(j.Names[j.View]))
			fmt.Fprintf(&b, "<p>Seen from <b>%s</b>'s side: the \"Win\" or \"Lose\" at the end is that player's.</p>\n<p lang=\"ja\" class=\"mut\"><b>%s</b> の側から見た映像です。最後の勝ち負けの表示は、このプレイヤーのものです。</p>\n", n, n)
		}
		for _, v := range replayvideo.Versions {
			size, ok := j.Files[v]
			if !ok {
				continue
			}
			n, src := videoVersionNames[v], videoPagePath+j.ID+"/"+v+".mp4"
			fmt.Fprintf(&b, "<h2>%s <span lang=\"ja\" class=\"mut\">%s</span></h2>\n<video controls playsinline preload=\"none\" src=\"%s\"></video>\n"+
				"<a class=\"dl\" href=\"%s?dl=1\">Download / 保存 (%d MB)</a>\n", n[0], n[1], src, src, max(1, (size+(1<<19))>>20))
		}
		fmt.Fprintf(&b, "<p>This video is deleted on <b>%s</b>, or earlier if the server needs the room. Save it if you want to keep it.</p>\n"+
			"<p class=\"mut\">Anyone who has this link can watch the video.</p>\n", j.Expires.UTC().Format("January 2, 2006, 15:04 UTC"))
		fmt.Fprintf(&b, "<div lang=\"ja\"><p>この動画は <b>%s</b> に削除されます（空き容量が足りないときは、それより早く削除されます）。残したい場合は保存してください。</p>\n"+
			"<p class=\"mut\">このリンクを知っている人は、だれでも動画を見られます。</p></div>\n", videoDateJA(j.Expires))
	case replayvideo.Failed:
		b.WriteString(videoHead(who, "") + head + `<p>This video couldn't be made. You can ask again with <code>/video</code> in Discord.</p>
<div lang="ja"><p>この動画は作成できませんでした。Discord の <code>/video</code> で、もう一度依頼できます。</p></div>
`)
	default:
		en, ja := "The video is being made. It is usually ready within a few hours.", "動画を作成しています。たいていは数時間以内にできあがります。"
		if j.State == replayvideo.Waiting {
			en, ja = "The video is waiting for its turn. It is usually ready within a few hours.", "動画は順番待ちです。たいていは数時間以内にできあがります。"
			if ahead > 0 {
				en, ja = en+" Videos before it: "+strconv.Itoa(ahead)+".", ja+"先に作成する動画："+strconv.Itoa(ahead)+" 本。"
			}
		}
		b.WriteString(videoHead(who, `<meta http-equiv="refresh" content="60">`) + head)
		fmt.Fprintf(&b, "<p>%s</p>\n<p>Keep this link. The page looks again every minute.</p>\n<div lang=\"ja\"><p>%s</p>\n<p>このリンクを保存しておいてください。ページは 1 分ごとに更新されます。</p></div>\n", en, ja)
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

func videoName(n string) string {
	if n == "" {
		return "?"
	}
	return n
}

func videoDateJA(t time.Time) string {
	t = t.In(time.FixedZone("JST", 9*3600))
	return fmt.Sprintf("%d年%d月%d日 %02d:%02d（日本時間）", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute())
}
