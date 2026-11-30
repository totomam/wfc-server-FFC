package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"wwfc/ffcboot"
	"wwfc/ffcedit"
	"wwfc/ffctable"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// FFC live balance overlay (FFCO v1, s129-online), admin only:
//   GET  /api/ffc/admin/table   -> {"tables": [{file, mode, rows, serial, crc, bytes}]}
//   POST /api/ffc/admin/table {"secret", "mode", "table": b64}
// mode "" / "default" = the base overlay <dir>/VDEE.ffco, else VDEE.<mode>.ffco. Format checked here only (magic,
// version, n, length, crc, file < 2); an empty table removes the overlay. The history copy is written first; if it
// fails the overlay is still installed and the reply carries "warning". Live at once: the Nd action "table" serves it.
//
// Full check (balance editor change): when config <balanceEditor><catalogDir> has a base catalog for the mode
// (VDEE[.<mode>].base.json) that matches the base table the server serves for that mode, the upload must also pass
// the console's own overlay rules (ffcedit, a twin of pn_ovl.c): else 400 {"error":"table_refused","reason":...}.
// No catalog, or a catalog for another package = the format check only, with a warning log.

const ffcTableBodyMax = 64 << 10

var (
	ffcTableCatalogDir string // config balanceEditor.catalogDir (set by StartServer)
	ffcTableCatalogs   ffcedit.Loader
)

// ffcTableFullCheck: nil = accepted (or no usable catalog: format check only), else the console's refusal.
func ffcTableFullCheck(mode string, data []byte) *ffcedit.RowError {
	if len(data) == 0 || ffcTableCatalogDir == "" {
		return nil
	}
	cat, err := ffcTableCatalogs.Load(ffcTableCatalogDir, ffcBonusGame, mode)
	if err != nil {
		logging.Warn("API", "table upload: no usable catalog for mode", aurora.Cyan(mode), "("+err.Error()+"): format check only")
		return nil
	}
	if err := cat.CheckServed(ffcboot.Dir, mode); err != nil {
		logging.Warn("API", "table upload: catalog not checked for mode", aurora.Cyan(mode), "("+err.Error()+"): format check only")
		return nil
	}
	_, rerr := cat.CheckFile(data)
	return rerr
}

type ffcTableRequest struct {
	AuthInfo
	Mode  string `json:"mode"`
	Table []byte `json:"table"`
}

func HandleFFCTable(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if _, err := parseGet(r, w, RoleModerator); err != nil {
			return
		}
		list, err := ffctable.List(ffcBonusGame)
		if err != nil {
			replyError(w, http.StatusInternalServerError, "table_error")
			return
		}
		replyOK(w, map[string]any{"tables": list})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, ffcTableBodyMax)
	var req ffcTableRequest
	if err := parsePost(r, w, &req, RoleModerator); err != nil {
		return
	}
	if _, err := ffctable.File(ffcBonusGame, req.Mode); err == nil {
		if rerr := ffcTableFullCheck(req.Mode, req.Table); rerr != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "table_refused", "reason": rerr.Error()})
			return
		}
	}
	res, err := ffctable.Install(ffcBonusGame, req.Mode, req.Table)
	switch {
	case errors.Is(err, ffctable.ErrTable):
		replyError(w, http.StatusBadRequest, APIErrorString(err.Error()))
		return
	case err != nil:
		logging.Error("API", "table upload:", err.Error())
		replyError(w, http.StatusInternalServerError, "table_error")
		return
	}
	logging.Notice("API", "table upload", aurora.Cyan(req.Mode), "bytes", aurora.Cyan(len(req.Table)))
	reply := map[string]any{"ok": true, "bytes": len(req.Table)}
	if warn := res.Warning(); warn != "" {
		logging.Warn("API", "table upload", aurora.Cyan(req.Mode), "-", warn)
		reply["warning"] = warn
	}
	replyOK(w, reply)
}
