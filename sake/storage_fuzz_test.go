package sake

import (
	"encoding/xml"
	"testing"
	"wwfc/common"
)

// FuzzSakeStorageRequest: SOAP body parsing, the login ticket decode and the per-field input checks for
// dental2ds/tbl_main_na must return errors for bad input, never panic.
func FuzzSakeStorageRequest(f *testing.F) {
	f.Add([]byte(`<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><ns1:CreateRecord xmlns:ns1="http://gamespy.net/sake"><ns1:gameid>3026</ns1:gameid><ns1:secretKey>NQP31X</ns1:secretKey><ns1:loginTicket>abc</ns1:loginTicket><ns1:tableid>tbl_main_na</ns1:tableid><ns1:values><ns1:RecordField><ns1:name>player_name</ns1:name><ns1:value><ns1:unicodeStringValue>HUNTER</ns1:unicodeStringValue></ns1:value></ns1:RecordField><ns1:RecordField><ns1:name>group1</ns1:name><ns1:value><ns1:intValue>3</ns1:intValue></ns1:value></ns1:RecordField></ns1:values></ns1:CreateRecord></soap:Body></soap:Envelope>`))
	f.Add([]byte(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><ns1:SearchForRecords xmlns:ns1="http://gamespy.net/sake"><ns1:filter>ownerid = 1</ns1:filter></ns1:SearchForRecords></soap:Body></soap:Envelope>`))
	f.Add([]byte(`<x/>`))
	table := GetTable("dental2ds", "tbl_main_na")
	if table == nil {
		f.Fatal("dental2ds/tbl_main_na not defined")
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		soap := StorageRequestEnvelope{}
		if xml.Unmarshal(body, &soap) != nil {
			return
		}
		req := soap.Body.Data
		ticket := common.GPCMLoginTicket{}
		_ = ticket.Unmarshal(req.LoginTicket)
		_, _ = getInputFields("fuzz", req, table, true)
		_, _ = getInputFields("fuzz", req, table, false)
	})
}
