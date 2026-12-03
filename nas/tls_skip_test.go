package nas

import (
	"path/filepath"
	"testing"
)

func TestSetupRealTLSMissingFilesIsQuiet(t *testing.T) {
	old := realTLSConfig
	realTLSConfig = nil
	t.Cleanup(func() { realTLSConfig = old })
	d := t.TempDir()
	setupRealTLS(filepath.Join(d, "nokey.pem"), filepath.Join(d, "nocert.pem"))
	if realTLSConfig != nil {
		t.Fatal("config set without files")
	}
}
