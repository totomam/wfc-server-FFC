package sake

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"wwfc/database"
	"wwfc/logging"
)

// A requested field that no record has is logged once per request, and a very long name is refused.
func TestMissingFieldIsLoggedOnce(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	logging.SetLevel(4)
	defer func() { log.SetOutput(os.Stderr); logging.SetLevel(0) }()
	records := make([]database.SakeRecord, 30)
	ask := func(names ...string) Result {
		buf.Reset()
		_, r := fillResponseValues("TEST", 0, nil, records, StorageRequestCommon{Fields: ArrayOfString{String: names}})
		return r
	}
	if r := ask("nothing"); r != ResultSuccess || strings.Count(buf.String(), "not found in record") != 1 {
		t.Errorf("result %v, log: %d lines", r, strings.Count(buf.String(), "\n"))
	}
	if r := ask("recordid", strings.Repeat("x", maxSakeFieldName)); r != ResultSuccess {
		t.Errorf("a name of %d characters: %v", maxSakeFieldName, r)
	}
	if r := ask("recordid", strings.Repeat("x", maxSakeFieldName+1)); r != ResultFieldTypeInvalid || buf.Len() > 200 {
		t.Errorf("a longer name: %v, %d bytes logged", r, buf.Len())
	}
}
