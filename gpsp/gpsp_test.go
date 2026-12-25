package gpsp

import (
	"bytes"
	"log"
	"os"
	"strconv"
	"strings"
	"testing"

	"wwfc/common"
	"wwfc/gpcm"
	"wwfc/logging"
)

func fields(over map[string]string) common.GameSpyCommand {
	v := map[string]string{"profileid": "1900000001", "sesskey": "1", "numopids": "1", "opids": "1900000002", "gamename": "dental2ds"}
	for k, x := range over {
		if x == "-" {
			delete(v, k)
		} else {
			v[k] = x
		}
	}
	return common.GameSpyCommand{OtherValues: v}
}

// The order of the fields in an error reply is random.
func isSearchError(s string) bool {
	return strings.HasPrefix(s, `\error\`) && strings.HasSuffix(s, `\final\`) &&
		strings.Contains(s, `\err\`+strconv.Itoa(gpcm.ErrSearch.ErrorCode)+`\`)
}

// Every missing or malformed field, a wrong count and an unknown session get the search error, never a list.
func TestOthersListRefusals(t *testing.T) {
	for _, c := range []map[string]string{
		{"profileid": "-"}, {"profileid": "x"}, {"profileid": "4294967296"}, {"profileid": "-1"},
		{"sesskey": "-"}, {"sesskey": "x"}, {"sesskey": "2147483648"},
		{"numopids": "-"}, {"numopids": "x"}, {"numopids": "2"}, {"numopids": "-1"},
		{"opids": "-"}, {"opids": "1|2"}, {"opids": ""}, {"gamename": "-"},
		{}, // well formed, but nobody is logged in with this session
	} {
		if got := handleOthersList(fields(c)); !isSearchError(got) {
			t.Errorf("%v: %q", c, got)
		}
	}
}

func TestSearch(t *testing.T) {
	if got := handleSearch(fields(nil)); !strings.Contains(got, `\bsrdone\`) {
		t.Errorf("search: %q", got)
	}
	for _, bad := range []string{"-", "x", "4294967296"} {
		if got := handleSearch(fields(map[string]string{"profileid": bad})); !isSearchError(got) {
			t.Errorf("profileid %q: %q", bad, got)
		}
	}
}

// Values from the network are logged escaped: a newline must not start a log line of its own.
func TestUntrustedValuesLoggedEscaped(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	logging.SetLevel(4)
	defer logging.SetLevel(0)
	const evil = "1\nN[GPCM]: made-up line"
	for _, f := range []string{"profileid", "sesskey", "numopids"} {
		buf.Reset()
		handleOthersList(fields(map[string]string{f: evil}))
		if out := buf.String(); strings.Contains(out, "\nN[GPCM]: made-up line") || !strings.Contains(out, `\nN[GPCM]: made-up line`) {
			t.Errorf("%s: raw value in the log: %q", f, out)
		}
	}
}
