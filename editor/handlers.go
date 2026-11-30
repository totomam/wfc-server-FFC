package editor

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
	"wwfc/ffcedit"
	"wwfc/ffctable"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

type rowKey struct{ file, id, field int }

// live is the overlay the server serves now for a mode.
type live struct {
	exists  bool
	rows    []ffcedit.Row
	serial  uint32
	crc     string
	invalid string // the file exists but is not a valid FFCO
	lock    string // optimistic lock token: "none", "<crc>-<serial>" or "invalid-<crc32 of the file>"
}

type draftFile struct {
	Mode    string        `json:"mode"`
	SavedAt time.Time     `json:"saved_at"`
	Rows    []ffcedit.Row `json:"rows"`
}

func modeName(m string) string {
	if m == "" {
		return "default"
	}
	return m
}

func (s *Server) readLive(mode string) (*live, error) {
	path, err := ffctable.FileIn(s.dir(), game, mode)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &live{lock: "none"}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, serial, crc, rerr := ffcedit.ParseFFCO(b)
	if rerr != nil {
		return &live{exists: true, invalid: rerr.Error(), lock: fmt.Sprintf("invalid-%08x", crc32.ChecksumIEEE(b))}, nil
	}
	c := fmt.Sprintf("%08x", crc)
	return &live{exists: true, rows: rows, serial: serial, crc: c, lock: fmt.Sprintf("%s-%d", c, serial)}, nil
}

func (s *Server) draftPath(mode string) (string, error) {
	p, err := ffctable.FileIn(filepath.Join(s.dir(), "drafts"), game, mode)
	if err != nil {
		return "", err
	}
	return p[:len(p)-len(".ffco")] + ".draft.json", nil
}

func (s *Server) readDraft(mode string) (*draftFile, error) {
	p, err := s.draftPath(mode)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			err = pe.Err // no file path in what the page shows
		}
		return nil, fmt.Errorf("the saved draft file is unreadable: %w", err)
	}
	d := &draftFile{}
	if err := json.Unmarshal(b, d); err != nil {
		// the JSON decoder's message (position + expected token) is all the page shows; drafts hold no secrets
		return nil, fmt.Errorf("the saved draft file is corrupt: %w", err)
	}
	return d, nil
}

// normalize: one row per (file, id, field), the last one wins (the console's rule), sorted by file, id, field.
func normalize(rows []ffcedit.Row) []ffcedit.Row {
	m := map[rowKey]int{}
	var out []ffcedit.Row
	for _, r := range rows {
		k := rowKey{r.File, r.ID, r.Field}
		if i, ok := m[k]; ok {
			out[i] = r
			continue
		}
		m[k] = len(out)
		out = append(out, r)
	}
	ffcedit.SortRows(out)
	return out
}

func rowMap(rows []ffcedit.Row) map[rowKey]int64 {
	m := map[rowKey]int64{}
	for _, r := range rows { // last row wins
		m[rowKey{r.File, r.ID, r.Field}] = int64(r.Value)
	}
	return m
}

// DiffEntry is one value players would see change: name, base, live (now), new (after publishing).
type DiffEntry struct {
	File      int    `json:"file"`
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Field     int    `json:"field"`
	FieldName string `json:"field_name"`
	Base      *int64 `json:"base"`
	Live      *int64 `json:"live"`
	New       *int64 `json:"new"`
}

// diff lists the (record, field) values that differ between two overlays (each: its row, else the base value).
func diff(cat *ffcedit.Catalog, from, to []ffcedit.Row) []DiffEntry {
	a, b := rowMap(from), rowMap(to)
	keys := map[rowKey]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []DiffEntry
	for k := range keys {
		e := DiffEntry{File: k.file, ID: k.id, Field: k.field, FieldName: fmt.Sprintf("field 0x%02x", k.field)}
		if r := cat.Rec(k.file, k.id); r != nil {
			e.Name = r.Name
			if v, ok := r.Value(k.field); ok {
				e.Base = &v
			}
		}
		if fd := cat.FieldInfo(k.file, k.field); fd != nil {
			e.FieldName = fd.Name
		}
		eff := func(m map[rowKey]int64) *int64 {
			if v, ok := m[k]; ok {
				return &v
			}
			return e.Base
		}
		e.Live, e.New = eff(a), eff(b)
		if same(e.Live, e.New, cat.FieldInfo(k.file, k.field)) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.File != y.File {
			return x.File < y.File
		}
		if x.ID != y.ID {
			return x.ID < y.ID
		}
		return x.Field < y.Field
	})
	return out
}

// same compares two values as the console stores them (masked to the field width).
func same(a, b *int64, fd *ffcedit.Field) bool {
	if a == nil || b == nil {
		return a == b
	}
	w := 4
	if fd != nil {
		w = fd.Width
	}
	m := uint64(0xffffffff)
	if w == 1 {
		m = 0xff
	} else if w == 2 {
		m = 0xffff
	}
	return uint64(*a)&m == uint64(*b)&m
}

type histView struct {
	ffctable.HistoryEntry
	Summary string `json:"summary"`
}

func (s *Server) history(cat *ffcedit.Catalog, mode string) []histView {
	h, err := ffctable.History(s.dir(), game, mode)
	if err != nil {
		return nil
	}
	out := make([]histView, 0, len(h))
	for _, e := range h {
		v := histView{HistoryEntry: e}
		switch {
		case e.Removed:
			v.Summary = "overlay removed (base values)"
		case !e.Valid:
			v.Summary = "invalid file"
		default:
			if b, err := os.ReadFile(filepath.Join(s.dir(), "history", e.Name)); err == nil {
				if rows, _, _, rerr := ffcedit.ParseFFCO(b); rerr == nil {
					v.Summary = summarize(cat, rows)
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func summarize(cat *ffcedit.Catalog, rows []ffcedit.Row) string {
	recs := [2]map[int]bool{{}, {}}
	for _, r := range rows {
		if r.File == 0 || r.File == 1 {
			recs[r.File][r.ID] = true
		}
	}
	names := []string{}
	for f := 0; f < 2; f++ {
		ids := []int{}
		for id := range recs[f] {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			if len(names) == 4 {
				break
			}
			if r := cat.Rec(f, id); r != nil {
				names = append(names, r.Name)
			}
		}
	}
	more := ""
	if n := len(recs[0]) + len(recs[1]); n > len(names) {
		more = fmt.Sprintf(" +%d more", n-len(names))
	}
	return fmt.Sprintf("%d rows: %d species, %d moves (%s%s)", len(rows), len(recs[0]), len(recs[1]), joinNames(names), more)
}

func joinNames(n []string) string {
	s := ""
	for i, x := range n {
		if i > 0 {
			s += ", "
		}
		s += x
	}
	return s
}

// loadMode: the catalog for mode (400 when there is none) + whether publishing is possible.
func (s *Server) loadMode(w http.ResponseWriter, mode string) (*ffcedit.Catalog, error, bool) {
	if mode == "" {
		mode = "default"
	}
	if _, err := ffctable.FileIn(s.dir(), game, mode); err != nil {
		errJSON(w, http.StatusBadRequest, "bad mode name")
		return nil, nil, false
	}
	cat, err := s.catalogs.Load(s.opt.CatalogDir, game, mode)
	if errors.Is(err, ffcedit.ErrNoCatalog) {
		errJSON(w, http.StatusNotFound, "no catalog for mode %s", mode)
		return nil, nil, false
	}
	if err != nil {
		logging.Error("EDITOR", "catalog:", err)
		errJSON(w, http.StatusInternalServerError, "catalog unreadable: %v", err)
		return nil, nil, false
	}
	return cat, cat.CheckServed(s.bootDir(), mode), true
}

type fieldView struct {
	*ffcedit.Field
	KindName string `json:"kind_name"`
	Group    string `json:"group"`
	Warn     string `json:"warn,omitempty"`
}

func (s *Server) handleData(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodGet) {
		return
	}
	if v, _ := s.authed(w, r); v == nil {
		return
	}
	mode := modeName(r.URL.Query().Get("mode"))
	cat, servedErr, ok := s.loadMode(w, mode)
	if !ok {
		return
	}
	lv, err := s.readLive(mode)
	if err != nil {
		errJSON(w, http.StatusInternalServerError, "live overlay unreadable")
		return
	}
	d, derr := s.readDraft(mode)
	draftErr := ""
	if derr != nil { // still serve the page (draft = live rows) so saving a draft can replace the broken file
		draftErr = derr.Error()
		logging.Warn("EDITOR", "mode", aurora.Cyan(mode), "-", draftErr)
	}
	draftRows, saved := normalize(lv.rows), false
	var savedAt *time.Time
	if d != nil {
		draftRows, saved, savedAt = normalize(d.Rows), true, &d.SavedAt
	}
	var fields []fieldView
	for _, f := range cat.AllFields() {
		fields = append(fields, fieldView{f, kindName[f.Kind], fieldGroup(f.File, f.Field), fieldWarning(f.File, f.Field)})
	}
	mem := map[int][]uint32{}
	for _, f := range cat.AllFields() {
		if f.File == 0 && f.Kind == ffcedit.KMem {
			mem[f.Field] = cat.MemberValues(f.Field)
		}
	}
	publish := map[string]any{"enabled": servedErr == nil}
	if servedErr != nil {
		publish["reason"] = "Publishing is disabled for this mode: " + servedErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":           mode,
		"package":        map[string]any{"counter": cat.Package.Counter, "tail_pool_bytes": cat.Package.TailPoolBytes, "table_sha256": cat.Table.SHA256},
		"publish":        publish,
		"fields":         fields,
		"groups":         GroupOrder,
		"records":        cat.Records,
		"standard_moves": cat.StandardAttacks(),
		"status_ids":     cat.StatusIDs,
		"mem_values":     mem,
		"look_fields":    ffcedit.LookFields(),
		"look_species":   cat.LookSpecies(),
		"live":           map[string]any{"exists": lv.exists, "rows": nonNil(lv.rows), "serial": lv.serial, "crc": lv.crc, "invalid": lv.invalid, "lock": lv.lock},
		"draft":          map[string]any{"rows": nonNil(draftRows), "saved": saved, "saved_at": savedAt, "error": draftErr},
		"problems":       problems(cat, draftRows),
		"diff":           nonNilDiff(diff(cat, lv.rows, draftRows)),
		"history":        s.history(cat, mode),
	})
}

func nonNil(r []ffcedit.Row) []ffcedit.Row {
	if r == nil {
		return []ffcedit.Row{}
	}
	return r
}

func nonNilDiff(d []DiffEntry) []DiffEntry {
	if d == nil {
		return []DiffEntry{}
	}
	return d
}

func problems(cat *ffcedit.Catalog, rows []ffcedit.Row) []ffcedit.RowError {
	if len(rows) == 0 {
		return []ffcedit.RowError{}
	}
	if errs := cat.Check(rows, true); errs != nil {
		return errs
	}
	return []ffcedit.RowError{}
}

func (s *Server) handleDraft(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	if v, _ := s.authed(w, r); v == nil {
		return
	}
	var req struct {
		Mode string        `json:"mode"`
		Rows []ffcedit.Row `json:"rows"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	mode := modeName(req.Mode)
	cat, _, ok := s.loadMode(w, mode)
	if !ok {
		return
	}
	rows := normalize(req.Rows)
	if len(rows) > ffcedit.MaxRows {
		errJSON(w, http.StatusBadRequest, "%d rows (max %d)", len(rows), ffcedit.MaxRows)
		return
	}
	for _, x := range rows {
		if x.File < 0 || x.File > 1 || x.Field < 0 || x.Field > 255 || x.ID < 0 || x.ID > 0xffff {
			errJSON(w, http.StatusBadRequest, "row out of the wire format (file 0/1, field 0..255, id 0..65535)")
			return
		}
	}
	p, err := s.draftPath(mode)
	if err != nil {
		errJSON(w, http.StatusBadRequest, "bad mode name")
		return
	}
	d := draftFile{Mode: mode, SavedAt: s.opt.Now().UTC(), Rows: nonNil(rows)}
	b, _ := json.Marshal(d)
	s.mu.Lock()
	err = writeFile0600(p, b)
	s.mu.Unlock()
	if err != nil {
		logging.Error("EDITOR", "draft save:", err)
		errJSON(w, http.StatusInternalServerError, "draft not saved")
		return
	}
	lv, err := s.readLive(mode)
	if err != nil {
		errJSON(w, http.StatusInternalServerError, "live overlay unreadable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved_at": d.SavedAt, "rows": d.Rows, "problems": problems(cat, rows),
		"diff": nonNilDiff(diff(cat, lv.rows, rows))})
}

// nextSerial: the highest serial in the live file and the mode's history, plus one.
func (s *Server) nextSerial(mode string, lv *live) uint32 {
	max := lv.serial
	if h, err := ffctable.HistoryHeld(s.dir(), game, mode); err == nil { // caller (install) holds ffctable.Lock
		for _, e := range h {
			if e.Valid && !e.Removed && e.Serial > max {
				max = e.Serial
			}
		}
	}
	return max + 1
}

func auditRows(d []DiffEntry) []auditRow {
	out := make([]auditRow, 0, len(d))
	for _, e := range d {
		out = append(out, auditRow{e.File, e.ID, e.Name, e.Field, e.Live, e.New})
	}
	return out
}

// install writes rows as the mode's new live overlay after the full check. Caller holds s.mu; install takes the
// ffctable writer lock (shared with the admin table API) around reading the live file, the lock check and the write.
func (s *Server) install(w http.ResponseWriter, r *http.Request, action, mode, lock string, rows []ffcedit.Row, entry string) {
	ffctable.Lock()
	defer ffctable.Unlock()
	cat, servedErr, ok := s.loadMode(w, mode)
	if !ok {
		return
	}
	if servedErr != nil && rows != nil { // removing an overlay is always safe
		errJSON(w, http.StatusConflict, "publishing is disabled for this mode: %v", servedErr)
		return
	}
	lv, err := s.readLive(mode)
	if err != nil {
		errJSON(w, http.StatusInternalServerError, "live overlay unreadable")
		return
	}
	if lock != lv.lock {
		errJSON(w, http.StatusConflict, "the live overlay changed since this page loaded it: reload first")
		return
	}
	var newSerial uint32
	var newCRC string
	var res ffctable.Result
	var d []DiffEntry
	if rows == nil { // remove
		if !lv.exists {
			errJSON(w, http.StatusBadRequest, "there is no overlay to remove")
			return
		}
		res, err = ffctable.InstallHeld(s.dir(), game, mode, nil)
		d = diff(cat, lv.rows, nil)
	} else {
		if errs := cat.Check(rows, false); len(errs) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the console would refuse this overlay: " + errs[0].Error(),
				"problems": cat.Check(rows, true)})
			return
		}
		newSerial = s.nextSerial(mode, lv)
		data := ffcedit.BuildFFCO(rows, newSerial)
		_, crc := ffcedit.EncodeRows(rows)
		newCRC = fmt.Sprintf("%08x", crc)
		res, err = ffctable.InstallHeld(s.dir(), game, mode, data)
		d = diff(cat, lv.rows, rows)
	}
	e := auditEntry{Time: s.opt.Now().UTC(), IP: clientIP(r), Action: action, Mode: mode, OldCRC: lv.crc, NewCRC: newCRC, Entry: entry, Rows: auditRows(d)}
	if lv.exists && lv.invalid == "" {
		e.OldSerial = &lv.serial
	}
	if err != nil {
		logging.Error("EDITOR", action, "failed:", err)
		e.Action, e.NewCRC, e.Rows, e.Note = action+"_failed", "", nil, "live overlay not written"
		if aerr := s.audit.write(e); aerr != nil {
			logging.Error("EDITOR", "audit log:", aerr)
		}
		errJSON(w, http.StatusInternalServerError, "%s failed", action)
		return
	}
	if rows != nil {
		e.NewSerial = &newSerial
	}
	hok := res.HistoryOK
	e.HistoryOK, e.History = &hok, res.History
	if !hok {
		e.History = res.HistoryErr
	}
	if err := s.audit.write(e); err != nil {
		logging.Error("EDITOR", "audit log:", err)
	}
	logging.Notice("EDITOR", action, "mode", aurora.Cyan(mode), "serial", aurora.Cyan(newSerial), "crc", aurora.Cyan(newCRC),
		"rows", aurora.Cyan(len(rows)), "from", aurora.Cyan(clientIP(r)))
	reply := map[string]any{"ok": true, "serial": newSerial, "crc": newCRC, "rows": len(rows), "history": res.History,
		"changed": nonNilDiff(d)}
	if warn := res.Warning(); warn != "" {
		logging.Warn("EDITOR", action, "mode", aurora.Cyan(mode), "-", warn)
		reply["warning"] = warn
	}
	writeJSON(w, http.StatusOK, reply)
}

func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	if v, _ := s.authed(w, r); v == nil {
		return
	}
	var req struct {
		Mode string `json:"mode"`
		Lock string `json:"lock"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	mode := modeName(req.Mode)
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.readDraft(mode)
	if err != nil {
		errJSON(w, http.StatusBadRequest, "%v (save the draft again to replace it)", err)
		return
	}
	if d == nil || len(d.Rows) == 0 {
		errJSON(w, http.StatusBadRequest, "no saved draft rows to publish (to go back to the base values use Remove overlay)")
		return
	}
	s.install(w, r, "publish", mode, req.Lock, normalize(d.Rows), "")
}

func (s *Server) handleRollback(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	if v, _ := s.authed(w, r); v == nil {
		return
	}
	var req struct {
		Mode  string `json:"mode"`
		Entry string `json:"entry"`
		Lock  string `json:"lock"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	mode := modeName(req.Mode)
	if _, err := ffctable.FileIn(s.dir(), game, mode); err != nil {
		errJSON(w, http.StatusBadRequest, "bad mode name")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := ffctable.ReadHistory(s.dir(), game, mode, req.Entry)
	if err != nil {
		errJSON(w, http.StatusNotFound, "no such history entry")
		return
	}
	rows, _, _, rerr := ffcedit.ParseFFCO(b)
	if rerr != nil {
		errJSON(w, http.StatusBadRequest, "that history entry is not an overlay (a removal or an invalid file)")
		return
	}
	s.install(w, r, "rollback", mode, req.Lock, rows, req.Entry)
}

func (s *Server) handleRemove(w http.ResponseWriter, r *http.Request) {
	if !onlyMethod(w, r, http.MethodPost) {
		return
	}
	if v, _ := s.authed(w, r); v == nil {
		return
	}
	var req struct {
		Mode string `json:"mode"`
		Lock string `json:"lock"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.install(w, r, "remove", modeName(req.Mode), req.Lock, nil, "")
}
