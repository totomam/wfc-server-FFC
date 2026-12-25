package nas

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"wwfc/common"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

var (
	dlcDir     = "./dlc"
	packageDir = "./package"
)

// Limits of a login form; a console sends about 20 short fields (batch 133).
const (
	maxAuthFields    = 128
	maxAuthFieldName = 64
)

func parseAuthRequest(r *http.Request) (map[string][]byte, error) {
	moduleName := getModuleName(r)

	err := r.ParseForm()
	if err != nil {
		logging.Error(moduleName, "Failed to parse form")
		return nil, errors.New("failed to parse form")
	}

	if len(r.PostForm) > maxAuthFields {
		logging.Error(moduleName, "Too many form fields:", aurora.Cyan(len(r.PostForm)))
		return nil, errors.New("too many form fields")
	}

	for key := range r.PostForm {
		if len(key) > maxAuthFieldName {
			logging.Error(moduleName, "Form field name too long:", aurora.Cyan(len(key)))
			return nil, errors.New("form field name too long")
		}
	}

	// Need to know this here to determine UTF-16 endianness (LE for DS, BE for Wii)
	// unitcd 0 = DS, 1 = Wii
	isWii := false
	if unitcdValues, ok := r.PostForm["unitcd"]; ok {
		unitcdDecoded, err := common.Base64DwcEncoding.DecodeString(unitcdValues[0])
		if err != nil {
			logging.Error(moduleName, "Invalid unitcd string in form")
			return nil, errors.New("invalid unitcd string in form")
		}
		isWii = len(unitcdDecoded) != 1 || unitcdDecoded[0] != '0'
	}

	var endianness binary.ByteOrder = binary.LittleEndian
	if isWii {
		endianness = binary.BigEndian
	}

	fields := map[string][]byte{}
	repeated := 0
	for key, values := range r.PostForm {
		if len(values) != 1 {
			repeated++ // one line for all of them, below (batch 135)
			continue
		}

		if strings.HasPrefix(key, "_") {
			// Values unique to CTGP/the Wiimmfi payload. Ignored for compatibility reasons.
			continue
		}

		parsed, err := common.Base64DwcEncoding.DecodeString(values[0])
		if err != nil {
			logging.Error(moduleName, "Invalid POST form value:", aurora.Cyan(key).String()+":", aurora.Cyan(len(values[0])), "bytes (not logged)")
			return nil, errors.New("invalid POST form value: " + key)
		}

		fields[key] = parsed

		reported := string(parsed)
		if authFieldIsSecret(key) {
			// Never log the value, at any level; the field name and length still show what the client sent.
			reported = redactedAuthField(parsed)
		} else if strings.EqualFold(key, "gsbrcd") {
			reported = common.LogSaveCode(string(parsed))
		} else if key == "ingamesn" || key == "devname" || key == "words" {
			// Special handling required for reporting the UTF-16 strings
			reported = common.UTF16Decode(parsed, endianness)
		}
		logging.Debug(moduleName, aurora.Cyan(key).String()+":", aurora.Cyan(reported))
	}

	if repeated > 0 {
		logging.Warn(moduleName, "Ignored form fields with no value or several:", aurora.Cyan(repeated))
	}
	return fields, nil
}

// Batch 12 audit item B: the per-field Debug lines above are the only place the NAS / Nd request maps are logged
// (account.go, dls*.go and profanity.go all read the map parseAuthRequest returns and log single, named fields).
// These keys carry credentials, so only their names are logged:
//   - passwd: the DWC account password/hash.
//   - token: on Nd (dls) requests the SVCLOC service token, which is what authenticates a userid there
//     (dls_token.go dlsUser); on /ac it would be a login token.
//   - challenge, authtoken, response: the login challenge and GameSpy auth token/response - not sent in these
//     forms by FFC today, redacted in case a client ever does.
//
// gsbrcd is shown as common.LogSaveCode does; userid, macadr and the other device/game fields are logged in full.
var authSecretFields = map[string]bool{
	"passwd":    true,
	"token":     true,
	"challenge": true,
	"authtoken": true,
	"response":  true,
}

func authFieldIsSecret(key string) bool { return authSecretFields[strings.ToLower(key)] }

func redactedAuthField(v []byte) string {
	return "<redacted, " + strconv.Itoa(len(v)) + " bytes>"
}

func writeAuthResponse(w http.ResponseWriter, reply map[string]string) {
	var response []byte
	param := url.Values{}
	for key, value := range reply {
		param.Set(key, common.Base64DwcEncoding.EncodeToString([]byte(value)))
	}
	response = []byte(param.Encode())
	response = []byte(strings.ReplaceAll(string(response), "%2A", "*"))

	// DWC treats the response like a null terminated string
	response = append(response, 0x00)

	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Content-Length", strconv.Itoa(len(response)))
	_, err := w.Write(response)
	if err != nil {
		logging.Error("NAS", "Error writing response:", err)
	}
}

func getDateTime() string {
	t := time.Now().UTC()
	return fmt.Sprintf("%04d%02d%02d%02d%02d%02d", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second())
}
