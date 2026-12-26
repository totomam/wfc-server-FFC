package common

import "testing"

// A long copy (its length needs more than a byte) is counted in full.
func TestB162Yaz1LongCopy(t *testing.T) {
	data := []byte{0b10000000, 'a', 0x00, 0x00, 0xEE} // one byte, then a copy of 0xEE + 0x12 = 256 from the byte before
	if ok, _ := VerifyYaz1Data("test", data, 257, 0); !ok {
		t.Error("the true size is refused")
	}
	if ok, _ := VerifyYaz1Data("test", append(data, 0, 0, 0, 0), 3, 0); ok {
		t.Error("257 bytes accepted for a size of 3")
	}
}
