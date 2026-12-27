package snmpmib

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain loads the package's reference MIB once before the tests run, so
// that test outcomes do not depend on execution order. This is needed because
// with the minimal fixtures used in this package (numeric roots, self-contained
// modules, and a deliberately invalid file), gosmi may fail to register a
// module added after a parse error or after the first OID resolution. Loading
// the reference fixture first works around that. Note: this freezing behavior
// is not observed with real vendor MIBs that import SNMPv2-SMI.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "snmpmib-test")
	if err != nil {
		panic(err)
	}

	path := filepath.Join(dir, "TEST-SENHUB-MIB")
	if err := os.WriteFile(path, []byte(testMIB), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}

	// Register the reference MIB before the registry can freeze.
	_ = Load([]string{dir}, testLogger())

	code := m.Run()

	_ = os.RemoveAll(dir)
	os.Exit(code)
}
