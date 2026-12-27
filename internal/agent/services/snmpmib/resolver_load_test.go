package snmpmib

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/logger"
)

// TestLoadWarnsAndRetriesOnUnreadableMIB vérifie que Load émet un avertissement
// (agrégé) pour les fichiers MIB illisibles, que l'avertissement est réémis à
// chaque appel (pas de cache d'échec), et que le resolver reste inactif.
// Les lignes de log sont décodées en JSON (et non comparées comme sous-chaînes
// brutes) afin d'être robuste à l'échappement des antislashs sous Windows.
func TestLoadWarnsAndRetriesOnUnreadableMIB(t *testing.T) {
	var buf bytes.Buffer
	zl := zerolog.New(&buf)
	ml := logger.NewModuleLogger(&zl, "test.snmpmib")

	dir := t.TempDir()
	for _, name := range []string{"BROKEN-1", "BROKEN-2", "BROKEN-3"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a mib\n"), 0o600); err != nil {
			t.Fatalf("failed to write broken MIB file %s: %v", name, err)
		}
	}

	// Premier Load : doit produire exactement une ligne warn agrégée.
	Load([]string{dir}, ml)

	var warnLines []map[string]any
	for _, line := range strings.Split(buf.String(), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m["level"] == "warn" {
			warnLines = append(warnLines, m)
		}
	}

	if len(warnLines) != 1 {
		t.Errorf("expected exactly 1 warn log line, got %d\nlogs:\n%s", len(warnLines), buf.String())
	} else {
		m := warnLines[0]
		if got, _ := m["dir"].(string); got != dir {
			t.Errorf("expected warn dir field %q, got %q\nlogs:\n%s", dir, got, buf.String())
		}
		if got, ok := m["failed"].(float64); !ok || got != float64(3) {
			t.Errorf("expected warn failed field 3, got %v\nlogs:\n%s", m["failed"], buf.String())
		}
		files, ok := m["files"].([]any)
		if !ok {
			t.Errorf("expected warn files field to be a list, got %T\nlogs:\n%s", m["files"], buf.String())
		} else {
			found := false
			for _, f := range files {
				if s, _ := f.(string); s == "BROKEN-1" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected warn files field to contain %q, got %v\nlogs:\n%s", "BROKEN-1", files, buf.String())
			}
		}
	}

	// Second Load : l'échec n'est pas mis en cache, on doit ré-avertir.
	buf.Reset()
	Load([]string{dir}, ml)

	retried := false
	for _, line := range strings.Split(buf.String(), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m["level"] == "warn" {
			retried = true
			break
		}
	}
	if !retried {
		t.Errorf("expected at least one warn log line on retry (failure should not be cached)\nlogs:\n%s", buf.String())
	}

	// Aucun MIB valide chargé : le resolver doit être inactif.
	r := Load([]string{dir}, ml)
	if _, ok := r.Resolve("1.3.6.1.4.1.99991.1"); ok {
		t.Errorf("expected Resolve to return ok=false with no valid MIBs loaded")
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
