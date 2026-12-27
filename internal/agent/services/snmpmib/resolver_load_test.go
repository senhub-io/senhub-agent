package snmpmib

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/logger"
)

// TestLoadWarnsAndRetriesOnUnreadableMIB épingle le comportement de Load face
// à un dossier contenant une MIB invalide : un avertissement est émis, le
// chemin en échec n'est pas mis en cache (il est réessayé et re-signalé au
// prochain appel), et le résolveur reste inactif.
func TestLoadWarnsAndRetriesOnUnreadableMIB(t *testing.T) {
	var buf bytes.Buffer
	zl := zerolog.New(&buf)
	ml := logger.NewModuleLogger(&zl, "test.snmpmib")

	dir := t.TempDir()
	broken := filepath.Join(dir, "BROKEN-MIB")
	if err := os.WriteFile(broken, []byte("this is not a valid MIB module\n"), 0o600); err != nil {
		t.Fatalf("failed to write broken MIB: %v", err)
	}

	_ = Load([]string{dir}, ml)

	logged := buf.String()
	for _, want := range []string{dir, "BROKEN-MIB", "could not be loaded"} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected log output to contain %q; got:\n%s", want, logged)
		}
	}

	// Le chemin en échec n'est pas mis en cache : un second appel doit
	// réessayer le fichier et re-signalé l'avertissement.
	buf.Reset()
	_ = Load([]string{dir}, ml)
	logged = buf.String()
	if !strings.Contains(logged, "could not be loaded") {
		t.Errorf("expected warning to reappear on retry; got:\n%s", logged)
	}

	r := Load([]string{dir}, ml)
	if _, ok := r.Resolve("1.3.6.1.4.1.99991.1"); ok {
		t.Errorf("expected resolver to be inactive for a directory with no valid MIB, got ok=true")
	}
}

// TestLoadConcurrentSamePathStaysEnabled épingle le chargement concurrent de
// plusieurs résolveurs partageant le même dossier : chaque appel doit obtenir
// un résolveur actif, et l'accès au store global doit être sûr (vérifié sous
// -race).
func TestLoadConcurrentSamePathStaysEnabled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "TEST-SENHUB-MIB"), []byte(testMIB), 0o600); err != nil {
		t.Fatalf("failed to write test MIB: %v", err)
	}

	const n = 8
	results := make([]*Resolver, n)

	// One shared logger: constructing a logger per goroutine would race in
	// the logger package's own setup, not in Load. The point here is to
	// race Load against the process-global MIB store.
	log := testLogger()

	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			results[i] = Load([]string{dir}, log)
		}(i)
	}
	wg.Wait()

	for i, r := range results {
		name, ok := r.Resolve("1.3.6.1.4.1.99991.1")
		if !ok || name != "testScalar" {
			t.Errorf("resolver %d: expected Resolve(\"1.3.6.1.4.1.99991.1\") = (\"testScalar\", true), got (%q, %v)", i, name, ok)
		}
	}
}
