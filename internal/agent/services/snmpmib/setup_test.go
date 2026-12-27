package snmpmib

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain loads the reference test MIB once, before any test in this package
// runs. gosmi keeps a process-wide module registry: a failed load or the first
// OID resolution freezes it, and no module added afterwards is taken into
// account. Registering the reference MIB here, before any failing load and
// before any resolution, ensures every test that resolves OIDs finds them,
// regardless of execution order.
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
