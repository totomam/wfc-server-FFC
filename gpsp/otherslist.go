package gpsp

import (
	"strconv"
	"strings"
	"wwfc/common"
	"wwfc/gpcm"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

func handleOthersList(command common.GameSpyCommand) string {
	moduleName := "GPSP"

	strProfileId, ok := command.OtherValues["profileid"]
	if !ok {
		logging.Error(moduleName, "Missing profileid in otherslist")
		return gpcm.ErrSearch.GetMessage()
	}

	profileId, err := strconv.ParseUint(strProfileId, 10, 32)
	if err != nil {
		logging.Error(moduleName, "Invalid profileid:", logging.SafeValue(strProfileId))
		return gpcm.ErrSearch.GetMessage()
	}

	moduleName = "GPSP:" + strconv.FormatUint(profileId, 10)
	logging.Info(moduleName, "Lookup otherslist for", aurora.Cyan(profileId))

	strSessionKey, ok := command.OtherValues["sesskey"]
	if !ok {
		logging.Error(moduleName, "Missing sesskey in otherslist")
		return gpcm.ErrSearch.GetMessage()
	}

	sessionKey, err := strconv.ParseInt(strSessionKey, 10, 32)
	if err != nil {
		logging.Error(moduleName, "Invalid sesskey:", logging.SafeValue(strSessionKey))
		return gpcm.ErrSearch.GetMessage()
	}

	numopids, ok := command.OtherValues["numopids"]
	if !ok {
		logging.Error(moduleName, "Missing numopids in otherslist")
		return gpcm.ErrSearch.GetMessage()
	}

	opids, ok := command.OtherValues["opids"]
	if !ok {
		logging.Error(moduleName, "Missing opids in otherslist")
		return gpcm.ErrSearch.GetMessage()
	}

	gameName, ok := command.OtherValues["gamename"]
	if !ok {
		logging.Error(moduleName, "Missing gamename in otherslist")
		return gpcm.ErrSearch.GetMessage()
	}

	numOpidsValue, err := strconv.Atoi(numopids)
	if err != nil {
		logging.Error(moduleName, "Invalid numopids:", logging.SafeValue(numopids))
		return gpcm.ErrSearch.GetMessage()
	}

	var opidsSplit []string
	if strings.Contains(opids, "|") {
		opidsSplit = strings.Split(opids, "|")
	} else if opids != "" && opids != "0" {
		opidsSplit = append(opidsSplit, opids)
	}

	if len(opidsSplit) != numOpidsValue && opids != "0" {
		logging.Error(moduleName, "Mismatch opids length with numopids:", aurora.Cyan(len(opidsSplit)), "!=", aurora.Cyan(numOpidsValue))
		return gpcm.ErrSearch.GetMessage()
	}

	// Lookup profile ID using GPCM
	uniqueNick, ok := gpcm.VerifyPlayerSearch(uint32(profileId), int32(sessionKey), gameName)
	if !ok {
		logging.Error(moduleName, "otherslist verify failed")
		return gpcm.ErrSearch.GetMessage()
	}

	return othersListAnswer(opidsSplit, uniqueNick)
}

// maxOthers is far above the friend roster of any DS game.
const maxOthers = 512

// othersListAnswer lists each profile id once, in the order asked. Anything that is not a profile id is left out.
func othersListAnswer(ids []string, uniqueNick string) string {
	var b strings.Builder
	b.WriteString(`\otherslist\`)
	seen := map[uint64]bool{}
	for _, s := range ids {
		id, err := strconv.ParseUint(s, 10, 32)
		if err != nil || id == 0 || seen[id] {
			continue
		}
		if len(seen) >= maxOthers {
			break
		}
		seen[id] = true
		b.WriteString(`\o\` + s + `\uniquenick\` + uniqueNick)
	}
	b.WriteString(`\oldone\\final\`)
	return b.String()
}
