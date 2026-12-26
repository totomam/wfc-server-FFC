package nas

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffcbonus"
	"wwfc/ffccollect"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// ndAction answers one Nd action. ctx carries the request's answer deadline (ndAnswerDeadline); actions that touch
// the database or the API news source pass it on, the others only read local regular files (common.ReadRegularFile).
type ndAction func(ctx context.Context, moduleName string, fields map[string][]byte) []byte

// noCtx adapts an action that needs no context.
func noCtx(f func(moduleName string, fields map[string][]byte) []byte) ndAction {
	return func(_ context.Context, moduleName string, fields map[string][]byte) []byte {
		return f(moduleName, fields)
	}
}

var dlsActions = map[string]ndAction{
	"count":    dlsCount,
	"list":     dlsList,
	"contents": dlsContents,
	"result":   dlsResult,
	"motd":     noCtx(dlsMotd),
	"modes":    noCtx(dlsModes),
	"lbname":   dlsLbName,
	"hub":      dlsHub,
	"boot":     noCtx(dlsBoot),
	"bootpart": noCtx(dlsBootPart),
	"table":    noCtx(dlsTable),
	// Retired v1 PACKAGE_WIRE actions (dls_retired.go): answered "nothing available", not 400.
	"package": noCtx(dlsRetiredPackage),
	"balance": noCtx(dlsRetiredBalance),
}

// Nd time limits (owner 2026-12-02, FFC-DECOMP SEC-144): the stage-0 loader cancels an unanswered Nd request after
// 30 s, and a cancel during the game's own disconnect freezes the console, so every Nd action answers or closes within
// 10 s (20 s ceiling from accept: the server's ReadTimeout, 10 s, bounds the request read before the handler starts).
//   - ndAnswerDeadline: the action's context deadline. Past it the handler answers the action's own error reply
//     (ndTimeoutReply) and the action finishes in the background (its database calls are cut by the same context and
//     by the NAS pool's statement_timeout, ndDBBounds).
//   - ndWriteDeadline: from the handler start to the last byte written; a client that stops reading is closed then.
//     Nd only: the other NAS handlers keep the server's WriteTimeout (nasWriteTimeout, 10 s); the /ffc/patch
//     download sets its own (api/ffc_patch.go ffcPatchWriteTimeout).
var (
	ndAnswerDeadline = 9 * time.Second
	ndWriteDeadline  = 10 * time.Second
)

// ndDBBounds: the NAS database pool (Nd result / lbname, abandon store). A stalled query or lock wait ends with an error
// before ndAnswerDeadline, so the action answers its own error reply ("err db", "err").
var ndDBBounds = database.Bounds{
	Statement: 8 * time.Second,
	Lock:      3 * time.Second,
	IdleInTx:  10 * time.Second,
	Connect:   5 * time.Second,
}

// ndTimeoutReply: what each action already answers when its data can't be read (the client handles all of these).
var ndTimeoutReply = map[string][]byte{
	"count":    {'0', 0},
	"list":     {},
	"contents": {},
	"result":   []byte("err db"),
	"motd":     {},
	"modes":    {},
	"lbname":   []byte("err"),
	"hub":      []byte("err"),
	"boot":     []byte("NONE"),
	"bootpart": []byte("NONE"),
	"table":    tableNone,
	"package":  []byte("NONE"),
	"balance":  emptyBalanceTable(),
}

// runNdAction runs f under ctx; if ctx ends first it returns the action's timeout reply at once.
func runNdAction(ctx context.Context, moduleName, action string, f ndAction, fields map[string][]byte) []byte {
	done := make(chan []byte, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logging.Error(moduleName, "Nd action", aurora.Cyan(action), "panic:", r)
				done <- ndTimeoutReply[action]
			}
		}()
		done <- f(ctx, moduleName, fields)
	}()
	select {
	case reply := <-done:
		return reply
	case <-ctx.Done():
		logging.Error(moduleName, "Nd action", aurora.Cyan(action), "timed out:", ctx.Err(), "-> error reply")
		return ndTimeoutReply[action]
	}
}

func handleDownloadEndpoint(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	// Last byte by start+ndWriteDeadline, else the connection is closed (also bounds the error replies below).
	if err := http.NewResponseController(w).SetWriteDeadline(start.Add(ndWriteDeadline)); err != nil {
		logging.Error("NAS", "Nd write deadline:", err)
	}
	moduleName := getModuleName(r)

	fields, err := parseAuthRequest(r)
	if err != nil {
		replyHTTPError(w, 400, "400 Bad Request")
		return
	}

	action := string(fields["action"])
	if action == "" {
		logging.Error(moduleName, "No action in form")
		replyHTTPError(w, 400, "400 Bad Request")
		return
	}

	rhgamecd, ok := fields["rhgamecd"]
	if !ok || !isValidRHGameCode(string(rhgamecd)) {
		logging.Error(moduleName, "Missing or invalid rhgamecd")
		replyHTTPError(w, 400, "400 Bad Request")
		return
	}

	action = strings.ToLower(action)
	if actionFunc, exists := dlsActions[action]; exists {
		ctx, cancel := context.WithDeadline(r.Context(), start.Add(ndAnswerDeadline))
		reply := runNdAction(ctx, moduleName, action, actionFunc, fields)
		cancel()
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", strconv.Itoa(len(reply)))
		_, err := w.Write(reply)
		if err != nil {
			logging.Error(moduleName, "Error writing response:", err)
		}
		if action == "count" || action == "list" || action == "contents" { // Bonus Data (batch 158)
			file := ""
			if action == "contents" {
				file = " " + logging.SafeValue(string(fields["contents"]))
			}
			logging.Info(moduleName, "Bonus Data", action+file, "for", string(rhgamecd)+":", len(reply), "bytes")
		}
		return
	}

	logging.Error(moduleName, "Unknown action:", aurora.Cyan(logging.SafeValue(action)))
	replyHTTPError(w, 400, "400 Bad Request")
}

// dlcFiles lists the servable Bonus Data files in dlc/<rhgamecd>/, sorted by name: regular files only, names of
// 1..32 chars without a leading dot (FFC parses the name with "%d" -> content id 1..64; docs/sessions/s74-online/
// bonus_data.md in the ffc-decomp repo). count, list and contents all use this one view so they always agree.
func dlcFiles(rhgamecd string) []os.DirEntry {
	dir, err := os.ReadDir(filepath.Join(dlcDir, rhgamecd))
	if err != nil {
		return nil
	}
	var files []os.DirEntry
	for _, e := range dir {
		name := e.Name()
		if !e.Type().IsRegular() || len(name) == 0 || len(name) > 32 || name[0] == '.' {
			continue
		}
		files = append(files, e)
	}
	return files
}

func dlsCount(ctx context.Context, moduleName string, fields map[string][]byte) []byte {
	return append([]byte(strconv.Itoa(len(dlcView(ctx, fields)))), 0)
}

// dlsList answers action=list (offset, num): one line per file, "name\tB64(desc)\tattr1\tattr2\tattr3\tsize\r\n".
// The client requires size == the byte length it later gets from action=contents.
func dlsList(ctx context.Context, moduleName string, fields map[string][]byte) []byte {
	files := dlcView(ctx, fields)
	offset, _ := strconv.Atoi(string(fields["offset"]))
	num, err := strconv.Atoi(string(fields["num"]))
	if offset < 0 || (err == nil && num < 0) {
		logging.Error(moduleName, "Negative list offset/num:", aurora.Cyan(logging.SafeValue(string(fields["offset"]))), aurora.Cyan(logging.SafeValue(string(fields["num"]))))
		return nil
	}
	if err != nil || num == 0 {
		num = len(files)
	}
	if offset > len(files) {
		offset = len(files)
	}
	// Clamp before adding: offset+num must not overflow (num=MaxInt made end negative)
	if num > len(files)-offset {
		num = len(files) - offset
	}
	end := offset + num
	var out []byte
	for _, e := range files[offset:end] {
		desc := base64.StdEncoding.EncodeToString([]byte("Bonus Data " + e.name))
		out = append(out, []byte(e.name+"\t"+desc+"\t\t\t\t"+strconv.FormatInt(e.size, 10)+"\r\n")...)
	}
	return out
}

// dlsContents answers action=contents (contents = file name): the raw file bytes. Only names that dlcView lists are
// served (no path separators, no traversal).
func dlsContents(ctx context.Context, moduleName string, fields map[string][]byte) []byte {
	rhgamecd := string(fields["rhgamecd"])
	want := string(fields["contents"])
	for _, e := range dlcView(ctx, fields) {
		if e.name == want {
			data, err := e.read(rhgamecd)
			if err != nil {
				return nil
			}
			ffccollect.Download(downloadKind(want), want, fields["userid"])
			return data
		}
	}
	logging.Error(moduleName, "Unknown Bonus Data file:", aurora.Cyan(logging.SafeValue(want)))
	return nil
}

// dlsMotd serves the login MOTD (ffc-decomp ROADMAP #54, s105-online; ffcbonus/motd.go) for the "motd" Nd action
// of the modded loader. No text -> an empty body (the client shows no box). Only the loader asks: stock games never.
func dlsMotd(moduleName string, fields map[string][]byte) []byte {
	s, err := ffcbonus.Motd(string(fields["rhgamecd"]))
	if err != nil {
		return []byte{}
	}
	return []byte(s)
}

// downloadKind: the dashboard's kind for a Bonus Data list entry by its content id (ffc-decomp s74-online): 1-64
// Bonus Data gifts, 65-99 news (modded package and generated), 165-180 mail; anything else counts as bonus.
func downloadKind(name string) string {
	id, err := strconv.Atoi(name)
	switch {
	case err != nil:
		return ffccollect.KindBonus
	case id >= 65 && id <= 99:
		return ffccollect.KindNews
	case id >= 165 && id <= 180:
		return ffccollect.KindMail
	}
	return ffccollect.KindBonus
}

func isValidRHGameCode(rhgamecd string) bool {
	if len(rhgamecd) != 4 {
		return false
	}

	return common.IsUppercaseAlphanumeric(rhgamecd)
}

// ctxBinder is *database.Connection: WithContext gives a copy whose calls use the request context. Test fakes don't
// implement it and are used as they are.
type ctxBinder interface {
	WithContext(ctx context.Context) *database.Connection
}

// bindStore returns s bound to ctx when s is the database (resultDB, lbNameDB), else s.
func bindStore[T any](ctx context.Context, s T) T {
	if b, ok := any(s).(ctxBinder); ok {
		if t, ok := any(b.WithContext(ctx)).(T); ok {
			return t
		}
	}
	return s
}
