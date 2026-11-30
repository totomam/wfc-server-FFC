package api

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wwfc/ffcboot"
	"wwfc/ffcedit"
	"wwfc/ffcedit/ffcetest"
	"wwfc/ffctable"
)

func ffcoBody(n int) []byte {
	rows := make([]byte, 0, 8*n)
	for i := 0; i < n; i++ {
		rows = append(rows, 0, 1)
		rows = binary.LittleEndian.AppendUint16(rows, uint16(i))
		rows = binary.LittleEndian.AppendUint32(rows, uint32(i))
	}
	b := []byte("FFCO\x01\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(n))
	b = binary.LittleEndian.AppendUint32(b, 3)
	b = binary.LittleEndian.AppendUint32(b, crc32.ChecksumIEEE(rows))
	return append(b, rows...)
}

func TestFFCTableHandler(t *testing.T) {
	apiSecret = "s3cret"
	ffctable.Dir = filepath.Join(t.TempDir(), "balance")
	b64 := base64.StdEncoding.EncodeToString
	post := func(secret, mode string, tbl []byte) (int, string) {
		body, _ := json.Marshal(map[string]string{"secret": secret, "mode": mode, "table": b64(tbl)})
		rec := httptest.NewRecorder()
		HandleFFCTable(rec, httptest.NewRequest("POST", "/api/ffc/admin/table", bytes.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	good := ffcoBody(5)
	if c, _ := post("no", "", good); c != 401 {
		t.Fatal("wrong secret:", c)
	}
	if c, _ := post("s3cret", "", good[:len(good)-1]); c != 400 {
		t.Fatal("short:", c)
	}
	badcrc := append([]byte(nil), good...)
	badcrc[17] ^= 1
	if c, b := post("s3cret", "", badcrc); c != 400 || !strings.Contains(b, "crc") {
		t.Fatal("crc:", c, b)
	}
	if c, _ := post("s3cret", "", ffcoBody(0)); c != 400 {
		t.Fatal("n=0:", c)
	}
	if c, _ := post("s3cret", "bad/mode", good); c != 400 {
		t.Fatal("mode:", c)
	}
	if c, b := post("s3cret", "", good); c != 200 {
		t.Fatal("upload:", c, b)
	}
	if c, b := post("s3cret", "blue", ffcoBody(2)); c != 200 {
		t.Fatal("mode upload:", c, b)
	}
	if got, _ := os.ReadFile(filepath.Join(ffctable.Dir, "VDEE.ffco")); !bytes.Equal(got, good) {
		t.Fatal("file bytes")
	}
	get := func(q string) (int, string) {
		rec := httptest.NewRecorder()
		HandleFFCTable(rec, adminGET("/api/ffc/admin/table", q))
		return rec.Code, rec.Body.String()
	}
	if c, _ := get("no"); c != 401 {
		t.Fatal("get wrong secret:", c)
	}
	c, b := get("s3cret")
	var out struct {
		Tables []ffctable.Installed `json:"tables"`
	}
	if c != 200 || json.Unmarshal([]byte(b), &out) != nil || len(out.Tables) != 2 || out.Tables[0].Mode != "blue" ||
		out.Tables[1].Mode != "default" || out.Tables[1].Rows != 5 || out.Tables[1].Serial != 3 {
		t.Fatal("list:", c, b)
	}
	if c, _ := post("s3cret", "", nil); c != 200 {
		t.Fatal("remove:", c)
	}
	if _, err := os.Stat(filepath.Join(ffctable.Dir, "VDEE.ffco")); err == nil {
		t.Fatal("not removed")
	}
}

// With a catalog that matches the served base table, uploads get the console's full check; without one (or with a
// catalog for another package) only the format check.
func TestFFCTableFullCheck(t *testing.T) {
	apiSecret = "s3cret"
	ffctable.Dir = filepath.Join(t.TempDir(), "balance")
	oldBoot, oldCat := ffcboot.Dir, ffcTableCatalogDir
	defer func() { ffcboot.Dir, ffcTableCatalogDir = oldBoot, oldCat }()
	ffcboot.Dir, ffcTableCatalogDir = t.TempDir(), t.TempDir()
	sum, err := ffcetest.WritePackage(ffcboot.Dir, "VDEE", "", []byte("synthetic table"))
	if err != nil {
		t.Fatal(err)
	}
	var cat map[string]any
	_ = json.Unmarshal(ffcetest.CatalogJSON(200), &cat)
	cat["table"].(map[string]any)["sha256"] = sum
	cb, _ := json.Marshal(cat)
	post := func(mode string, tbl []byte) (int, string) {
		body, _ := json.Marshal(map[string]string{"secret": "s3cret", "mode": mode, "table": base64.StdEncoding.EncodeToString(tbl)})
		rec := httptest.NewRecorder()
		HandleFFCTable(rec, httptest.NewRequest("POST", "/api/ffc/admin/table", bytes.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	good := ffcedit.BuildFFCO([]ffcedit.Row{{File: 0, ID: 1, Field: 1, Value: 7}}, 1)
	bad := ffcedit.BuildFFCO([]ffcedit.Row{{File: 0, ID: 1, Field: 0x34, Value: 7}}, 1) // no enemy support
	if c, b := post("", bad); c != 200 {
		t.Fatal("no catalog: format only", c, b)
	}
	_ = os.WriteFile(filepath.Join(ffcTableCatalogDir, "VDEE.base.json"), cb, 0o600)
	if c, b := post("", bad); c != 400 || !strings.Contains(b, "table_refused") || !strings.Contains(b, "no enemy support") {
		t.Fatal("full check:", c, b)
	}
	if c, b := post("", good); c != 200 {
		t.Fatal("good:", c, b)
	}
	if c, b := post("", nil); c != 200 {
		t.Fatal("remove:", c, b)
	}
	cat["table"].(map[string]any)["sha256"] = strings.Repeat("0", 64)
	cb, _ = json.Marshal(cat)
	_ = os.WriteFile(filepath.Join(ffcTableCatalogDir, "VDEE.base.json"), cb, 0o600)
	if c, b := post("", bad); c != 200 {
		t.Fatal("other package: format only", c, b)
	}
}
