package snmpmib

import (
	"os"
	"path/filepath"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

func testLogger() *logger.ModuleLogger {
	return logger.NewModuleLogger(logger.NewLogger(&cliArgs.ParsedArgs{}), "test.snmpmib")
}

// A single, self-contained fixture MIB under a private enterprise arc
// (99991, fiction — no real equipment). It mixes plain OBJECT IDENTIFIER
// nodes (for Resolve) with typed OBJECT-TYPE objects (for ResolveRich):
// Counter32/Gauge32, UNITS, an enumerated INTEGER and a free-form OCTET
// STRING. Counter32/Gauge32 and the OBJECT-TYPE macro are defined inline
// so the fixture needs no external standard MIB.
//
// Everything lives in ONE module on purpose: gosmi keeps a process-global
// store, and loading two separate enterprise subtrees makes a later
// lookup into the second one miss once the first has been queried. One
// module sidesteps that entirely.
const testMIB = `TEST-SENHUB-MIB DEFINITIONS ::= BEGIN

Counter32 ::= [APPLICATION 1] IMPLICIT INTEGER (0..4294967295)
Gauge32   ::= [APPLICATION 2] IMPLICIT INTEGER (0..4294967295)
OBJECT-TYPE MACRO ::= BEGIN END

testRoot   OBJECT IDENTIFIER ::= { 1 3 6 1 4 1 99991 }
testScalar OBJECT IDENTIFIER ::= { testRoot 1 }
testColumn OBJECT IDENTIFIER ::= { testRoot 2 }

testInPackets OBJECT-TYPE
    SYNTAX Counter32  UNITS "packets"  MAX-ACCESS read-only  STATUS current
    DESCRIPTION "Number of test packets received since agent start."
    ::= { testRoot 10 }

testLoad OBJECT-TYPE
    SYNTAX Gauge32  UNITS "percent"  MAX-ACCESS read-only  STATUS current
    DESCRIPTION "Current fictional load, as a percentage."
    ::= { testRoot 11 }

testStatus OBJECT-TYPE
    SYNTAX INTEGER { up(1), down(2), testing(3) }  MAX-ACCESS read-only  STATUS current
    DESCRIPTION "Fictional operational status of the test entity."
    ::= { testRoot 12 }

testLabel OBJECT-TYPE
    SYNTAX OCTET STRING  MAX-ACCESS read-only  STATUS current
    DESCRIPTION "Free-form fictional label for the test entity."
    ::= { testRoot 13 }

END
`

// testResolver is loaded once in TestMain from the single fixture MIB.
//
// gosmi keeps a process-global store that supports only a single
// load-then-query cycle: once any OID has been resolved, a later Load no
// longer registers new nodes. So the fixture is loaded here, before the
// first Resolve, and every test shares this one resolver rather than
// calling Load itself.
var testResolver *Resolver

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "snmpmib-test-mibs")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "TEST-SENHUB-MIB"), []byte(testMIB), 0o644); err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	testResolver = Load([]string{dir}, testLogger())
	// Smoke-check: a fixture MIB that fails to parse yields a disabled
	// resolver, and every test then fails with an opaque ok=false. Fail
	// loudly here, with the cause, instead.
	if _, ok := testResolver.Resolve("1.3.6.1.4.1.99991.1"); !ok {
		_ = os.RemoveAll(dir)
		panic("snmpmib: test fixture TEST-SENHUB-MIB did not load")
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestResolver_LoadsLocalMIBAndResolves(t *testing.T) {
	r := testResolver

	if name, ok := r.Resolve("1.3.6.1.4.1.99991.1"); !ok || name != "testScalar" {
		t.Errorf("exact node: got %q,%v want testScalar,true", name, ok)
	}
	// Leading dot tolerated.
	if name, ok := r.Resolve(".1.3.6.1.4.1.99991.2"); !ok || name != "testColumn" {
		t.Errorf("leading-dot node: got %q,%v want testColumn,true", name, ok)
	}
	// Instance OID (table-column row index) → nearest ancestor + suffix.
	if name, ok := r.Resolve("1.3.6.1.4.1.99991.2.7"); !ok || name != "testColumn.7" {
		t.Errorf("instance OID: got %q,%v want testColumn.7,true", name, ok)
	}
	// Unrelated OID → miss.
	if name, ok := r.Resolve("1.3.6.1.4.1.88888.1"); ok {
		t.Errorf("unrelated OID should miss, got %q", name)
	}
}

func TestResolver_DisabledWhenNoPaths(t *testing.T) {
	r := Load(nil, testLogger())
	if _, ok := r.Resolve("1.3.6.1.2.1.1.3.0"); ok {
		t.Error("resolver with no MIB paths must always miss")
	}
	// nil resolver is safe too.
	var nilR *Resolver
	if _, ok := nilR.Resolve("1.3.6.1.2.1.1.1.0"); ok {
		t.Error("nil resolver must miss")
	}
}
