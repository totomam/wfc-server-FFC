package qr2

var gpErrorCallback func(uint32, string)

func SetGPErrorCallback(callback func(uint32, string)) {
	gpErrorCallback = callback
}

// CallGPErrorForTest calls the installed callback (tests only).
func CallGPErrorForTest(profileID uint32, reason string) { gpErrorCallback(profileID, reason) }
