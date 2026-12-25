package common

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// Tokens the server made are read back; one whose magic is wrong is refused, even when all else about it is right.
func TestTokensNeedTheirMagic(t *testing.T) {
	var a NASAuthToken
	if err := a.Unmarshal(NASAuthToken{UserID: 4242, UnitCode: 1}.Marshal()); err != nil || a.UserID != 4242 || a.UnitCode != 1 {
		t.Fatalf("own token: %+v, %v", a, err)
	}
	var l GPCMLoginTicket
	if err := l.Unmarshal(GPCMLoginTicket{ProfileID: 1000000001}.Marshal()); err != nil || l.ProfileID != 1000000001 {
		t.Fatalf("own ticket: %+v, %v", l, err)
	}
	seal := func(v any, size int, key, iv []byte) []byte {
		var b bytes.Buffer
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
		data := append(b.Bytes(), make([]byte, size-b.Len())...)
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
		return data
	}
	now := uint64(time.Now().UTC().Unix())
	bad := NASAuthToken{IssueTime: now, UserID: 4242, Magic: [8]byte{'x'}}
	if err := a.Unmarshal("NDS" + Base64DwcEncoding.EncodeToString(seal(bad, nasAuthTokenSize, authTokenKey, authTokenIV))); !errors.Is(err, ErrTokenMagic) {
		t.Errorf("login token with a wrong magic: %v", err)
	}
	badTicket := GPCMLoginTicket{IssueTime: now, ProfileID: 1000000001, Magic: [4]byte{'x'}}
	if err := l.Unmarshal(base64.StdEncoding.EncodeToString(seal(badTicket, gpcmLoginTicketSize, loginTicketKey, loginTicketIV))); !errors.Is(err, ErrTokenMagic) {
		t.Errorf("ticket with a wrong magic: %v", err)
	}
}
