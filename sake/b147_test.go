package sake

import (
	"errors"
	"testing"
)

func TestWriteRefused(t *testing.T) {
	old := profileBanned
	defer func() { profileBanned = old }()
	asked := 0
	profileBanned = func(pid uint32) (bool, error) {
		asked++
		if pid == 3 {
			return false, errors.New("down")
		}
		return pid == 1, nil
	}
	for _, action := range []string{"CreateRecord", "UpdateRecord", "DeleteRecord", "RateRecord"} {
		if !writeRefused("T", action, 1) || writeRefused("T", action, 2) || writeRefused("T", action, 3) {
			t.Fatal("wrong answer for", action)
		}
	}
	asked = 0
	for _, action := range []string{"GetMyRecords", "SearchForRecords", "GetSpecificRecords", "GetRandomRecords", "GetRecordCount", "GetRecordLimit"} {
		if writeRefused("T", action, 1) || asked != 0 {
			t.Fatal("a read was checked:", action)
		}
	}
}
