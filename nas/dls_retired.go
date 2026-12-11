package nas

import (
	"encoding/binary"
	"hash/crc32"
	"wwfc/logging"

	"github.com/logrusorgru/aurora/v3"
)

// Retired v1 PACKAGE_WIRE Nd actions "package" and "balance" (retired in 1864000, s127: stage-0 serves boot/bootpart,
// the live overlay is "table"). Until batch 12 they fell through to the unknown-action path (HTTP 400 + an Error line
// per request) - correct for the client (it fails = vanilla play) but noisy for a loader that is only out of date.
// Owner (batch 12 audit item D): answer them the way each action itself answered "nothing available" when it was
// live, so an old v1 loader degrades to vanilla quietly, with one Info line:
//   - package: "NONE", what dlsPackage answered with no file; the client's PkgCheck fails it = stock code, the same as
//     a stock server (and the same marker boot/bootpart/table use for "nothing").
//   - balance: a well-formed EMPTY FFCB table (count 0, correct CRC), what dlsBalance answered with no file - the v1
//     client's BalanceParse expects one well-formed shape, never a malformed one, so not "NONE" or an empty body.
// Nothing is read from disk: there is no v1 content to serve any more.

func dlsRetiredPackage(moduleName string, fields map[string][]byte) []byte {
	logRetiredAction(moduleName, "package", fields)
	return []byte("NONE")
}

func dlsRetiredBalance(moduleName string, fields map[string][]byte) []byte {
	logRetiredAction(moduleName, "balance", fields)
	return emptyBalanceTable()
}

func logRetiredAction(moduleName, action string, fields map[string][]byte) {
	logging.Info(moduleName, "Retired v1 Nd action", aurora.Cyan(action), "answered as nothing available (old loader), player", aurora.Cyan(bootPlayerTag(fields)))
}

// emptyBalanceTable: the v1 BALANCE_WIRE empty table (ffc-decomp docs/online/BALANCE_WIRE.md), byte for byte what
// dlsBalance answered before 1864000: 12-byte header ("FFCB", version 1, count 0) + CRC32 of the header.
func emptyBalanceTable() []byte {
	buf := make([]byte, 16)
	copy(buf[0:4], "FFCB")
	buf[4] = 1 // version
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	crc := crc32.ChecksumIEEE(buf[0:12])
	binary.LittleEndian.PutUint32(buf[12:16], crc)
	return buf
}
