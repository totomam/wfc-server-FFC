package sake

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"wwfc/common"
	"wwfc/database"
	"wwfc/ffccollect"
	"wwfc/filter"
	"wwfc/logging"

	"github.com/jackc/pgx/v5"
	"github.com/logrusorgru/aurora/v3"
)

const (
	SOAPEnvNamespace = "http://schemas.xmlsoap.org/soap/envelope/"
	SakeNamespace    = "http://gamespy.net/sake"
)

const (
	ResultSuccess             = Result("Success")             // 4xx51
	ResultDatabaseUnavailable = Result("DatabaseUnavailable") // 4xx58
	ResultLoginTicketInvalid  = Result("LoginTicketInvalid")  // 4xx59
	ResultLoginTicketExpired  = Result("LoginTicketExpired")  // 4xx60
	ResultSecretKeyInvalid    = Result("SecretKeyInvalid")    // 4xx52
	ResultTableNotFound       = Result("TableNotFound")       // 4xx61
	ResultRecordNotFound      = Result("RecordNotFound")      // 4xx62
	ResultFieldNotFound       = Result("FieldNotFound")       // 4xx63
	ResultFieldTypeInvalid    = Result("FieldTypeInvalid")    // 4xx64
	ResultNoPermission        = Result("NoPermission")        // 4xx65
	ResultRecordLimitReached  = Result("RecordLimitReached")  // 4xx66
	ResultAlreadyRated        = Result("AlreadyRated")        // 4xx67
	ResultNotRateable         = Result("NotRateable")         // 4xx68
	ResultNotOwned            = Result("NotOwned")            // 4xx69
	ResultFilterInvalid       = Result("FilterInvalid")       // 4xx70
	ResultSortInvalid         = Result("SortInvalid")         // 4xx71
	ResultTargetFilterInvalid = Result("TargetFilterInvalid") // 4xx80
	ResultUnknownError        = Result("UnknownError")        // 4xx72
	ResultAlreadyReported     = Result("AlreadyReported")     // 4xx72
	ResultNotModerated        = Result("NotModerated")        // 4xx72
	ResultCategoryInvalid     = Result("CategoryInvalid")     // 4xx72
	ResultDuplicateRecord     = Result("DuplicateRecord")     // 4xx72
	ResultServiceDisabled     = Result("ServiceDisabled")     // 4xx53
)

type Result string

type StorageRequestEnvelope struct {
	XMLName xml.Name           `xml:"http://schemas.xmlsoap.org/soap/envelope/ Envelope"`
	Body    StorageRequestBody `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
}

type StorageRequestBody struct {
	Data StorageRequestCommon `xml:",any"`
}

// Combined struct for all of the different operations:
// CreateRecord, UpdateRecord, DeleteRecord, SearchForRecords, GetMyRecords
// GetSpecificRecords, GetRandomRecords, GetRecordCount, RateRecord, GetRecordLimit
type StorageRequestCommon struct {
	XMLName      xml.Name
	GameID       int32         `xml:"gameid"`
	LoginTicket  string        `xml:"loginTicket"`
	SecretKey    string        `xml:"secretKey"`
	TableID      string        `xml:"tableid"`
	RecordID     int32         `xml:"recordid"`
	Fields       ArrayOfString `xml:"fields"`
	Filter       string        `xml:"filter"`
	Sort         string        `xml:"sort"`
	Offset       int32         `xml:"offset"`
	Max          int32         `xml:"max"`
	TargetFilter string        `xml:"targetFilter"`
	Surrounding  int32         `xml:"surrounding"`
	OwnerIDs     ArrayOfInt    `xml:"ownerids"`
	CacheFlag    bool          `xml:"cacheFlag"`
	RecordIDs    ArrayOfInt    `xml:"recordids"`
	Rating       byte          `xml:"rating"`

	Values ArrayOfRecordField `xml:"values"`
}

// Combined struct for all of the different value types:
// ByteValue, ShortValue, IntValue, FloatValue, AsciiStringValue
// UnicodeStringValue, BooleanValue, DateAndTimeValue, BinaryDataValue
// Int64Value
type CommonValue struct {
	XMLName xml.Name
	Value   string `xml:"value"`
}

type StorageResponseEnvelope struct {
	XMLName       xml.Name            `xml:"s:Envelope"`
	NamespaceSoap string              `xml:"xmlns:s,attr"`
	Body          StorageResponseBody `xml:"s:Body"`
}

type StorageResponseBody struct {
	CreateRecordResponse     *CreateRecordResponse     `xml:"http://gamespy.net/sake CreateRecordResponse"`
	UpdateRecordResponse     *UpdateRecordResponse     `xml:"http://gamespy.net/sake UpdateRecordResponse"`
	GetMyRecordsResponse     *GetMyRecordsResponse     `xml:"http://gamespy.net/sake GetMyRecordsResponse"`
	SearchForRecordsResponse *SearchForRecordsResponse `xml:"http://gamespy.net/sake SearchForRecordsResponse"`

	GetRandomRecordsResponse   *GetRandomRecordsResponse   `xml:"http://gamespy.net/sake GetRandomRecordsResponse"`
	GetSpecificRecordsResponse *GetSpecificRecordsResponse `xml:"http://gamespy.net/sake GetSpecificRecordsResponse"`
	DeleteRecordResponse       *DeleteRecordResponse       `xml:"http://gamespy.net/sake DeleteRecordResponse"`
	RateRecordResponse         *RateRecordResponse         `xml:"http://gamespy.net/sake RateRecordResponse"`
	GetRecordCountResponse     *GetRecordCountResponse     `xml:"http://gamespy.net/sake GetRecordCountResponse"`
	GetRecordLimitResponse     *GetRecordLimitResponse     `xml:"http://gamespy.net/sake GetRecordLimitResponse"`
}

type CreateRecordResponse struct {
	CreateRecordResult Result
	RecordID           int32 `xml:"recordid"`
}

type UpdateRecordResponse struct {
	UpdateRecordResult Result
}

type GetMyRecordsResponse struct {
	GetMyRecordsResult Result
	Values             ArrayOfArrayOfRecordValue `xml:"values"`
}

type SearchForRecordsResponse struct {
	SearchForRecordsResult Result
	Values                 ArrayOfArrayOfRecordValue `xml:"values"`
}

type RecordField struct {
	Name  string      `xml:"name"`
	Value RecordValue `xml:"value"`
}

type RecordValue struct {
	Value CommonValue `xml:",any"`
}

type ArrayOfString struct {
	String []string `xml:"string"`
}

type ArrayOfInt struct {
	Int []int32 `xml:"int"`
}

type ArrayOfRecordValue struct {
	RecordValues []RecordValue `xml:"RecordValue"`
}

type ArrayOfArrayOfRecordValue struct {
	ArrayOfRecordValue []ArrayOfRecordValue `xml:"ArrayOfRecordValue"`
}

type ArrayOfRecordField struct {
	RecordFields []RecordField `xml:"RecordField"`
}

var (
	sakeTypeToTag = map[database.SakeFieldType]string{
		database.SakeFieldTypeByte:          "byteValue",
		database.SakeFieldTypeShort:         "shortValue",
		database.SakeFieldTypeInt:           "intValue",
		database.SakeFieldTypeFloat:         "floatValue",
		database.SakeFieldTypeAsciiString:   "asciiStringValue",
		database.SakeFieldTypeUnicodeString: "unicodeStringValue",
		database.SakeFieldTypeBoolean:       "booleanValue",
		database.SakeFieldTypeDateAndTime:   "dateAndTimeValue",
		database.SakeFieldTypeBinaryData:    "binaryDataValue",
		database.SakeFieldTypeInt64:         "int64Value",
	}

	tagToSakeType = common.ReverseMap(sakeTypeToTag).(map[string]database.SakeFieldType)

	storageRequestHandlers = map[string]func(moduleName string, profileId uint32, gameInfo common.GameInfo, request StorageRequestCommon) StorageResponseBody{
		SakeNamespace + "/CreateRecord":     createRecord,
		SakeNamespace + "/UpdateRecord":     updateRecord,
		SakeNamespace + "/GetMyRecords":     getMyRecords,
		SakeNamespace + "/SearchForRecords": searchForRecords,

		SakeNamespace + "/GetRandomRecords":   getRandomRecords,
		SakeNamespace + "/GetSpecificRecords": getSpecificRecords,
		SakeNamespace + "/DeleteRecord":       deleteRecord,
		SakeNamespace + "/RateRecord":         rateRecord,
		SakeNamespace + "/GetRecordCount":     getRecordCount,
		SakeNamespace + "/GetRecordLimit":     getRecordLimit,
	}
)

func handleStorageRequest(w http.ResponseWriter, r *http.Request) {
	moduleName := "SAKE:Storage:" + r.RemoteAddr

	headerAction := r.Header.Get("SOAPAction")
	if headerAction == "" {
		logging.Error(moduleName, "No SOAPAction in header")
		writeSoapFault(w, "Client", "Missing SOAPAction header")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		logging.Error(moduleName, "Failed to read request body:", err)
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	// Parse the SOAP request XML
	soap := StorageRequestEnvelope{}
	err = xml.Unmarshal(body, &soap)
	if err != nil {
		logging.Error(moduleName, "Received invalid XML:", err)
		writeSoapFault(w, "Client", "Invalid request XML")
		return
	}

	response := StorageResponseEnvelope{
		NamespaceSoap: SOAPEnvNamespace,
	}

	xmlName := soap.Body.Data.XMLName.Space + "/" + soap.Body.Data.XMLName.Local
	if headerAction == xmlName || headerAction == `"`+xmlName+`"` {
		handler, ok := storageRequestHandlers[xmlName]
		if !ok {
			logging.Error(moduleName, "Unknown SOAPAction:", aurora.Cyan(logging.SafeValue(xmlName)))
			writeSoapFault(w, "Client", "Unknown SOAPAction")
			return
		}

		profileId, gameInfo, result := getRequestIdentity(moduleName, soap.Body.Data)
		if result != ResultSuccess {
			logging.Error(moduleName, "Failed to get request identity:", aurora.Cyan(result))
			response.Body.setResultTag(xmlName, result)
		} else {
			// Batch 95: what was asked, once the caller is known; never the bodies (up to 1 MB each, from anybody).
			logging.Info(moduleName, "Profile", aurora.Cyan(profileId), aurora.Yellow(soap.Body.Data.XMLName.Local), "game", aurora.Cyan(gameInfo.Name),
				"table", aurora.Cyan(logging.SafeValue(soap.Body.Data.TableID)), "request bytes", len(body))
			countPlaza(gameInfo, soap.Body.Data.XMLName.Local, profileId)
			if writeRefused(moduleName, soap.Body.Data.XMLName.Local, profileId) {
				response.Body.setResultTag(xmlName, ResultNoPermission)
			} else {
				response.Body = handler(moduleName, profileId, gameInfo, soap.Body.Data)
			}
		}
	} else {
		logging.Error(moduleName, "Invalid SOAPAction or XML request:", aurora.Cyan(logging.SafeValue(headerAction)))
		writeSoapFault(w, "Client", "SOAPAction does not match the request body")
		return
	}

	out, err := xml.Marshal(response)
	if err != nil {
		logging.Error(moduleName, "Failed to marshal response:", err)
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	logging.Info(moduleName, "Responding with", len(out), "bytes")

	payload := append([]byte(xml.Header), out...)

	writeStorageAnswer(moduleName, w, payload)
}

// Batch 163: a Team Plaza search can answer 54 KB, and a console on a weak Wi-Fi took more than the server's 10 s for it (it got 48 KB,
// then an error). Only the sending gets more time, and only for long answers.
var (
	longAnswer        = 8 << 10
	longAnswerTimeout = 60 * time.Second
)

func writeStorageAnswer(moduleName string, w http.ResponseWriter, payload []byte) {
	if len(payload) > longAnswer {
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(longAnswerTimeout)); err != nil {
			logging.Warn(moduleName, "No longer time limit for a long answer:", err)
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	if _, err := w.Write(payload); err != nil {
		logging.Error(moduleName, "Failed to write response:", err)
	}
}

// profileBanned is db.ProfileBanned (a test replaces it).
var profileBanned = func(profileId uint32) (bool, error) { return db.ProfileBanned(profileId) }

// writeRefused (batch 147): a banned player changes nothing here; reading stays possible.
func writeRefused(moduleName, action string, profileId uint32) bool {
	switch action {
	case "CreateRecord", "UpdateRecord", "DeleteRecord", "RateRecord":
	default:
		return false
	}
	banned, err := profileBanned(profileId)
	if err != nil {
		logging.Error(moduleName, "Failed to look up a ban:", err) // the request itself will report a database that is down
		return false
	}
	if banned {
		logging.Notice(moduleName, "Refused", action, "of banned profile", aurora.Cyan(profileId))
	}
	return banned
}

// writeSoapFault replies with a SOAP 1.1 fault instead of an empty body.
func writeSoapFault(w http.ResponseWriter, code string, message string) {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(message))
	payload := []byte(xml.Header + `<soap:Envelope xmlns:soap="` + SOAPEnvNamespace + `"><soap:Body><soap:Fault><faultcode>soap:` + code +
		`</faultcode><faultstring>` + escaped.String() + `</faultstring></soap:Fault></soap:Body></soap:Envelope>`)

	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(payload)
}

const maxSortLen = 256 // batch 95

func getRequestIdentity(moduleName string, request StorageRequestCommon) (uint32, common.GameInfo, Result) {
	gameInfo := common.GetGameInfoByID(int(request.GameID))
	if gameInfo == nil {
		logging.Error(moduleName, "Invalid game ID:", aurora.Cyan(request.GameID))
		return 0, common.GameInfo{}, ResultDatabaseUnavailable
	}

	if !gameServed(gameInfo.Name) {
		logging.Warn(moduleName, "Storage refused for a game this server does not serve:", aurora.Cyan(gameInfo.Name))
		return 0, common.GameInfo{}, ResultDatabaseUnavailable
	}

	if len(request.Filter) > filter.MaxLength || len(request.TargetFilter) > filter.MaxLength || len(request.Sort) > maxSortLen {
		logging.Warn(moduleName, "Filter or sort too long:", len(request.Filter), len(request.TargetFilter), len(request.Sort))
		return 0, common.GameInfo{}, ResultFilterInvalid
	}

	if gameInfo.SecretKey != request.SecretKey {
		logging.Error(moduleName, "Mismatch", aurora.BrightCyan(gameInfo.Name), "secret key (values not logged), length", aurora.Cyan(len(request.SecretKey)))
		return 0, common.GameInfo{}, ResultSecretKeyInvalid
	}

	loginTicket := common.GPCMLoginTicket{}
	if err := loginTicket.Unmarshal(request.LoginTicket); err != nil {
		logging.Error(moduleName, err)
		return 0, common.GameInfo{}, ResultLoginTicketInvalid
	}

	return loginTicket.ProfileID, *gameInfo, ResultSuccess
}

func createRecord(moduleName string, profileId uint32, gameInfo common.GameInfo, request StorageRequestCommon) StorageResponseBody {
	if reached, err := db.IsMaxSakeRecordsReached(profileId, MaxSakeRecordsPerProfile); err != nil {
		logging.Error(moduleName, "Failed to check max sake records:", err)
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultDatabaseUnavailable,
		}}
	} else if reached {
		logging.Error(moduleName, "Profile", aurora.Cyan(profileId), "has reached the maximum number of sake records")
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultRecordLimitReached,
		}}
	}

	if request.TableID == "" {
		logging.Error(moduleName, "No table ID provided")
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultTableNotFound,
		}}
	}

	table := GetTable(gameInfo.Name, request.TableID)
	if table != nil && table.Reserved {
		// Reserved for special handler
		logging.Error(moduleName, "Attempt to create record in reserved table", aurora.Cyan(request.TableID), "in game", aurora.BrightCyan(gameInfo.Name))
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultNoPermission,
		}}
	}

	if table == nil {
		// Undefined table: there is no field schema to store a record against
		// (upstream panicked in getInputFields with a nil map here)
		logging.Error(moduleName, "Attempt to create record in undefined table", aurora.Cyan(request.TableID), "in game", aurora.BrightCyan(gameInfo.Name))
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultTableNotFound,
		}}
	}

	if !table.AllowsPublicCreate() {
		logging.Error(moduleName, "Attempt to create record in table that doesn't allow public create", aurora.Cyan(request.TableID), "in game", aurora.BrightCyan(gameInfo.Name))
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultNoPermission,
		}}
	}

	var record database.SakeRecord
	var result Result
	record.Fields, result = getInputFields(moduleName, request, table, true)
	if result != ResultSuccess {
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: result,
		}}
	}

	var provided []string
	for _, f := range request.Values.RecordFields {
		provided = append(provided, f.Name)
	}
	if missing := table.MissingRequiredFields(provided); len(missing) != 0 {
		logging.Error(moduleName, "Create in table", aurora.Cyan(request.TableID), "is missing", aurora.Cyan(len(missing)), "required fields, first:", aurora.Cyan(missing[0]))
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultFieldNotFound,
		}}
	}

	if table.CheckRecordFunc != nil {
		if bad := table.CheckRecordFunc(record.Fields); bad != "" {
			logging.Error(moduleName, "Create in table", aurora.Cyan(request.TableID), "refused: invalid value for field", aurora.Cyan(bad).String()+":", aurora.Cyan(record.Fields[bad].Value))
			return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
				CreateRecordResult: ResultFieldTypeInvalid,
			}}
		}
	}

	record.GameId = gameInfo.GameID
	record.TableId = request.TableID
	record.RecordId = 0
	record.OwnerId = int32(profileId)

	var recordId int32
	var err error
	if table != nil && table.EnforceLimit && table.LimitPerOwner > 0 {
		recordId, err = db.InsertSakeRecordLimited(record, table.LimitPerOwner)
		if err == database.ErrSakeRecordLimit {
			logging.Error(moduleName, "Profile", aurora.Cyan(profileId), "has reached the record limit of table", aurora.Cyan(request.TableID))
			return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
				CreateRecordResult: ResultRecordLimitReached,
			}}
		}
	} else {
		// TODO: Limit number of fields a user can have
		recordId, err = db.InsertSakeRecord(record)
	}
	if err != nil {
		logging.Error(moduleName, "Failed to insert sake record into the database:", err)
		return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
			CreateRecordResult: ResultDatabaseUnavailable,
		}}
	}

	logging.Info(moduleName, "Created record in table", aurora.Cyan(record.TableId), "with ID", aurora.Cyan(recordId), "for profile", aurora.Cyan(profileId))

	return StorageResponseBody{CreateRecordResponse: &CreateRecordResponse{
		CreateRecordResult: ResultSuccess,
		RecordID:           recordId,
	}}
}

func getMyRecords(moduleName string, profileId uint32, gameInfo common.GameInfo, request StorageRequestCommon) StorageResponseBody {
	if len(request.Fields.String) == 0 {
		// GameSpy client doesn't consider zero fields valid
		return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
			GetMyRecordsResult: "BadNumFields",
		}}
	}
	if request.TableID == "" {
		logging.Error(moduleName, "No table ID provided")
		return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
			GetMyRecordsResult: ResultTableNotFound,
		}}
	}

	table := GetTable(gameInfo.Name, request.TableID)
	if table != nil && table.Reserved {
		logging.Error(moduleName, "Attempt to get my records from reserved table", aurora.Cyan(request.TableID))
		return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
			GetMyRecordsResult: ResultTableNotFound,
		}}
	}

	records, err := db.GetSakeRecords(gameInfo.GameID, []int32{int32(profileId)}, request.TableID, nil, request.Fields.String, request.Filter)
	if err != nil {
		logging.Error(moduleName, "Failed to get sake records from the database:", err)
		if err == pgx.ErrNoRows {
			return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
				GetMyRecordsResult: ResultRecordNotFound,
			}}
		}
		if errors.Is(err, database.ErrSakeFilterUnsupported) {
			return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
				GetMyRecordsResult: ResultFilterInvalid,
			}}
		}
		return StorageResponseBody{GetMyRecordsResponse: &GetMyRecordsResponse{
			GetMyRecordsResult: ResultDatabaseUnavailable,
		}}
	}

	responseValues, result := fillResponseValues(moduleName, profileId, table, records, request)
	response := GetMyRecordsResponse{
		GetMyRecordsResult: result,
		Values:             responseValues,
	}
	logging.Info(moduleName, "Returning", aurora.Cyan(len(records)), "records from table", aurora.Cyan(request.TableID), "for profile", aurora.Cyan(profileId))

	return StorageResponseBody{GetMyRecordsResponse: &response}
}

// recordLocks serialise the checked updates of a record (this process is the only writer).
var recordLocks [64]sync.Mutex

func updateRecord(moduleName string, profileId uint32, gameInfo common.GameInfo, request StorageRequestCommon) StorageResponseBody {
	if request.TableID == "" {
		logging.Error(moduleName, "No table ID provided")
		return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
			UpdateRecordResult: ResultTableNotFound,
		}}
	}

	table := GetTable(gameInfo.Name, request.TableID)
	if table != nil && table.Reserved {
		// Reserved for special handler
		logging.Error(moduleName, "Attempt to update record in reserved table", aurora.Cyan(request.TableID), "in game", aurora.BrightCyan(gameInfo.Name))
		return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
			UpdateRecordResult: ResultNoPermission,
		}}
	}

	if !table.AllowsOwnerUpdate() {
		logging.Error(moduleName, "Attempt to update record in table that doesn't allow owner update", aurora.Cyan(request.TableID), "in game", aurora.BrightCyan(gameInfo.Name))
		return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
			UpdateRecordResult: ResultNoPermission,
		}}
	}

	var record database.SakeRecord
	var result Result
	record.Fields, result = getInputFields(moduleName, request, table, false)
	if result != ResultSuccess {
		return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
			UpdateRecordResult: result,
		}}
	}

	record.GameId = gameInfo.GameID
	record.TableId = request.TableID
	record.RecordId = int32(request.RecordID)
	record.OwnerId = int32(profileId)

	if table.CheckRecordFunc != nil {
		// Batch 99: read, check and write are one step per record, or two updates that each pass could together store what
		// the check refuses.
		lock := &recordLocks[uint32(record.RecordId)%uint32(len(recordLocks))]
		lock.Lock()
		defer lock.Unlock()
		// An update may carry only some fields: check the record as it will be stored (stored fields with the
		// input applied), so a slot's rules follow its rev_id_N even when rev_id_N itself isn't in this request.
		stored, err := sakeStoredRecordFields(gameInfo.GameID, int32(profileId), request.TableID, record.RecordId)
		if err != nil {
			logging.Error(moduleName, "Failed to read the stored record for the update check:", err)
			return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
				UpdateRecordResult: ResultDatabaseUnavailable,
			}}
		}
		merged := make(map[string]database.SakeField, len(stored)+len(record.Fields))
		for k, v := range stored {
			merged[k] = v
		}
		for k, v := range record.Fields {
			merged[k] = v
		}
		if bad := table.CheckRecordFunc(merged); bad != "" {
			logging.Error(moduleName, "Update of record", aurora.Cyan(record.RecordId), "refused: invalid value for field", aurora.Cyan(bad).String()+":", aurora.Cyan(merged[bad].Value))
			return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
				UpdateRecordResult: ResultFieldTypeInvalid,
			}}
		}
	}

	err := db.UpdateSakeRecord(record, int32(profileId))
	if err != nil {
		logging.Error(moduleName, "Failed to update sake record in the database:", err)
		if err == database.ErrSakeNotOwned {
			return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
				UpdateRecordResult: ResultNotOwned,
			}}
		}
		if err == pgx.ErrNoRows {
			return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
				UpdateRecordResult: ResultRecordNotFound,
			}}
		}
		if err == database.ErrSakeFieldLimitExceeded {
			// UNTESTED: unreachable for dental2ds (Hardened table, 82 fixed fields) and never run for any
			// game; NoPermission is a guess, the real SAKE server's code for this case is unknown.
			return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
				UpdateRecordResult: ResultNoPermission,
			}}
		}
		return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
			UpdateRecordResult: ResultDatabaseUnavailable,
		}}
	}

	logging.Info(moduleName, "Updated record", aurora.Cyan(record.RecordId), "in table", aurora.Cyan(record.TableId), "for profile", aurora.Cyan(profileId))

	return StorageResponseBody{UpdateRecordResponse: &UpdateRecordResponse{
		UpdateRecordResult: ResultSuccess,
	}}
}

func searchForRecords(moduleName string, profileId uint32, gameInfo common.GameInfo, request StorageRequestCommon) StorageResponseBody {
	var records []database.SakeRecord

	if request.TableID == "" {
		logging.Error(moduleName, "No table ID provided")
		return StorageResponseBody{SearchForRecordsResponse: &SearchForRecordsResponse{
			SearchForRecordsResult: ResultTableNotFound,
		}}
	}

	table := GetTable(gameInfo.Name, request.TableID)

	if table != nil && table.SearchForRecordsHandler != nil {
		var ok bool
		records, ok = table.SearchForRecordsHandler(moduleName, request)
		if !ok {
			return StorageResponseBody{SearchForRecordsResponse: &SearchForRecordsResponse{
				SearchForRecordsResult: ResultUnknownError,
			}}
		}
	} else if table != nil && table.Reserved {
		logging.Error(moduleName, "Attempt to search for records in reserved table", aurora.Cyan(request.TableID))
		return StorageResponseBody{SearchForRecordsResponse: &SearchForRecordsResponse{
			SearchForRecordsResult: ResultTableNotFound,
		}}
	} else {
		ownerIds := request.OwnerIDs.Int
		if !table.AllowsPublicRead() {
			ownerIds = []int32{int32(profileId)}
		}

		var err error
		records, err = getSharedRecords(gameInfo.GameID, table, ownerIds, request.TableID, nil, request.Fields.String, request.Filter)
		if err != nil {
			logging.Error(moduleName, "Failed to get sake records from the database:", err)
			if errors.Is(err, database.ErrSakeFilterUnsupported) {
				return StorageResponseBody{SearchForRecordsResponse: &SearchForRecordsResponse{
					SearchForRecordsResult: ResultFilterInvalid,
				}}
			}
			return StorageResponseBody{SearchForRecordsResponse: &SearchForRecordsResponse{
				SearchForRecordsResult: ResultDatabaseUnavailable,
			}}
		}
	}

	sortRecords(records, request.Sort)
	if exact := len(records); table != nil && table.TeamPlaza {
		var err error
		if records, err = addPlazaTeams(gameInfo.GameID, table, profileId, request, records); err != nil {
			logging.Error(moduleName, "Failed to add other Team Plaza teams:", err) // the exact matches are still shown
		}
		if len(records) > exact {
			logging.Info(moduleName, "Team Plaza:", aurora.Cyan(exact), "matches,", aurora.Cyan(len(records)-exact), "other teams added")
		}
	}

	// Enforce the offset and maximum number of records after sorting
	records = applyOffsetMax(records, request.Offset, request.Max)

	responseValues, result := fillResponseValues(moduleName, profileId, table, records, request)
	response := SearchForRecordsResponse{
		SearchForRecordsResult: result,
		Values:                 responseValues,
	}
	logging.Info(moduleName, "Found", aurora.Cyan(len(records)), "records in table", aurora.Cyan(request.TableID), "for profile", aurora.Cyan(profileId), "with filter", aurora.Cyan(request.Filter))

	return StorageResponseBody{SearchForRecordsResponse: &response}
}

func getInputFields(moduleName string, request StorageRequestCommon, table *SakeTable, useDefault bool) (map[string]database.SakeField, Result) {
	if len(request.Values.RecordFields) > MaxSakeFieldsPerRecord {
		logging.Error(moduleName, "Too many fields in record:", aurora.Cyan(len(request.Values.RecordFields)))
		return nil, ResultFieldTypeInvalid
	}
	var fields map[string]database.SakeField
	if useDefault {
		fields = table.GetDefaultFields()
	} else {
		fields = make(map[string]database.SakeField)
	}

	for _, field := range request.Values.RecordFields {
		value := field.Value.Value.Value
		fieldType, ok := tagToSakeType[field.Value.Value.XMLName.Local]
		if !ok {
			logging.Error(moduleName, "Invalid field type tag:", aurora.Cyan(field.Value.Value.XMLName.Local))
			return nil, ResultFieldTypeInvalid
		}
		if field.Name == "update_time" {
			// Server-owned (set on every create/update). Some games send their own clock value in
			// UpdateRecord (dental2ds does); ignore it rather than failing the whole request.
			continue
		}
		if field.Name == "ownerid" || field.Name == "recordid" || field.Name == "gameid" || field.Name == "tableid" {
			logging.Error(moduleName, "Attempt to set reserved field:", aurora.Cyan(field.Name))
			return nil, ResultNoPermission
		}
		if table != nil && table.TextIsUTF8Bytes && fieldType == database.SakeFieldTypeUnicodeString {
			if value, ok = joinUTF8Bytes(value); !ok {
				logging.Error(moduleName, "Text is not UTF-8 in field", aurora.Cyan(field.Name))
				return nil, ResultFieldTypeInvalid
			}
		}
		sakeField := database.SakeField{
			Type:  fieldType,
			Value: value,
		}
		if result := table.CheckValidField(field.Name, sakeField); result != ResultSuccess {
			logging.Error(moduleName, "Invalid value for field", aurora.Cyan(field.Name).String()+":", aurora.Cyan(value))
			return nil, result
		}
		var result Result
		sakeField.Value, result = table.FilterFieldFromClient(field.Name, value)
		if result != ResultSuccess {
			logging.Error(moduleName, "Failed to filter from client value for field", aurora.Cyan(field.Name), ":", aurora.Cyan(result))
			return nil, result
		}
		fields[field.Name] = sakeField
	}
	return fields, ResultSuccess
}

func fillResponseValues(moduleName string, profileId uint32, table *SakeTable, records []database.SakeRecord, request StorageRequestCommon) (ArrayOfArrayOfRecordValue, Result) {
	// The response holds len(records) * len(Fields) values. Fields is attacker-controlled and was uncapped: a 1 MiB
	// SOAP body can carry ~40k field names, each producing a value per record (recordid/ownerid always do), which
	// marshals to hundreds of MB and is copied again by the logging below - a memory DoS. A real client asks for a
	// handful of fields; cap at the same bound as a stored record's field count.
	if len(request.Fields.String) > MaxSakeFieldsPerRecord {
		logging.Error(moduleName, "Too many requested fields:", aurora.Cyan(len(request.Fields.String)))
		return ArrayOfArrayOfRecordValue{}, ResultFieldTypeInvalid
	}
	for _, field := range request.Fields.String {
		if len(field) > maxSakeFieldName {
			logging.Error(moduleName, "Requested field name too long:", aurora.Cyan(len(field)))
			return ArrayOfArrayOfRecordValue{}, ResultFieldTypeInvalid
		}
	}
	missing := map[string]bool{} // each missing field is logged once, not for every record
	var response ArrayOfArrayOfRecordValue
	for _, field := range request.Fields.String {
		if field != "my_rating" || len(records) == 0 {
			continue
		}
		var recordIds []int32
		for _, record := range records {
			recordIds = append(recordIds, record.RecordId)
		}
		tables := map[string]bool{}
		for _, record := range records {
			tables[record.TableId] = true
		}
		for tableID := range tables {
			myRatings, err := db.GetSakeMyRatings(records[0].GameId, tableID, int32(profileId), recordIds)
			if err != nil {
				logging.Error(moduleName, "Failed to get ratings from the database:", err)
				return ArrayOfArrayOfRecordValue{}, ResultDatabaseUnavailable
			}
			for i := range records {
				if records[i].TableId == tableID {
					records[i].MyRating = myRatings[records[i].RecordId]
				}
			}
		}
		break
	}
	for _, record := range records {
		valueArray := ArrayOfRecordValue{}
		for _, field := range request.Fields.String {
			if field == "ownerid" {
				valueArray.RecordValues = append(valueArray.RecordValues, RecordValue{Value: CommonValue{
					XMLName: xml.Name{Local: "intValue"},
					Value:   strconv.FormatInt(int64(int32(record.OwnerId)), 10),
				}})
				continue
			}
			if field == "recordid" {
				valueArray.RecordValues = append(valueArray.RecordValues, RecordValue{Value: CommonValue{
					XMLName: xml.Name{Local: "intValue"},
					Value:   strconv.FormatInt(int64(int32(record.RecordId)), 10),
				}})
				continue
			}

			if v, ok := syntheticField(record, field); ok {
				valueArray.RecordValues = append(valueArray.RecordValues, RecordValue{Value: v})
				continue
			}

			var fieldValue *database.SakeField
			for name, value := range record.Fields {
				if name == field {
					fieldValue = &value
					break
				}
			}
			if fieldValue == nil {
				if !missing[field] {
					missing[field] = true
					logging.Warn(moduleName, "Field", aurora.Cyan(logging.SafeValue(field)), "not found in record", aurora.Cyan(record.RecordId))
				}
				valueArray = ArrayOfRecordValue{}
				break
			}

			var result Result
			fieldValue.Value, result = table.FilterFieldFromDatabase(field, fieldValue.Value, record.OwnerId == int32(profileId))
			if result != ResultSuccess {
				logging.Error(moduleName, "Failed to filter to client value for field", aurora.Cyan(field), ":", aurora.Cyan(result))
				return ArrayOfArrayOfRecordValue{}, result
			}
			fieldValue.Value = ffcBadgeName(record.TableId, field, record.OwnerId, profileId, fieldValue.Value) // #78
			if limit, ok := fieldLimit(table, field); ok {
				if record.TableId == table.Partner { // batch 143: a team of the other game
					fieldValue.Value = textForOtherGame(fieldValue.Value, record.TableId == ffcBadgeTable)
					if field == "player_name" && fieldValue.Value == "" {
						fieldValue.Value = "?" // the list would show an empty row
					}
				}
				fieldValue.Value = fitText(fieldValue.Value, limit)
			}
			value := fillValue(fieldValue.Type, fieldValue.Value)
			valueArray.RecordValues = append(valueArray.RecordValues, RecordValue{Value: value})
		}
		if len(valueArray.RecordValues) == 0 {
			continue
		}
		response.ArrayOfRecordValue = append(response.ArrayOfRecordValue, valueArray)
	}
	return response, ResultSuccess
}

func fillValue(valueType database.SakeFieldType, value string) CommonValue {
	return CommonValue{
		XMLName: xml.Name{Local: sakeTypeToTag[valueType]},
		Value:   value,
	}
}

func (body *StorageResponseBody) setResultTag(xmlName string, result Result) {
	switch xmlName {
	case SakeNamespace + "/CreateRecord":
		body.CreateRecordResponse = &CreateRecordResponse{
			CreateRecordResult: result,
		}
	case SakeNamespace + "/UpdateRecord":
		body.UpdateRecordResponse = &UpdateRecordResponse{
			UpdateRecordResult: result,
		}
	case SakeNamespace + "/GetMyRecords":
		body.GetMyRecordsResponse = &GetMyRecordsResponse{
			GetMyRecordsResult: result,
		}
	case SakeNamespace + "/SearchForRecords":
		body.SearchForRecordsResponse = &SearchForRecordsResponse{SearchForRecordsResult: result}
	default:
		body.setExtraResultTag(xmlName, result)
	}
}

// sakeStoredRecordFields returns the owner's stored record's fields (nil, nil if there is no such record: the update
// itself then fails with RecordNotFound/NotOwned). A variable so tests can run without a database.
var sakeStoredRecordFields = func(gameID int, ownerID int32, tableID string, recordID int32) (map[string]database.SakeField, error) {
	records, err := db.GetSakeRecords(gameID, []int32{ownerID}, tableID, []int32{recordID}, nil, "")
	if err != nil || len(records) == 0 {
		return nil, err
	}
	return records[0].Fields, nil
}

// plazaCount is ffccollect.Download (a test replaces it); a no-op unless <ffcStats><enabled>.
var plazaCount = ffccollect.Download

// countPlaza (batch 37, data review "Team Plaza activity"): one FFC Sake request of an authenticated player, per
// server day and operation, with distinct players (ffc_downloads kind plaza). Other games are not counted. op is the
// name of a known operation (the handler map), never request text.
func countPlaza(gameInfo common.GameInfo, op string, profileId uint32) {
	if gameInfo.Name != pveGameName {
		return
	}
	plazaCount(ffccollect.KindPlaza, op, []byte(strconv.FormatUint(uint64(profileId), 10)))
}
