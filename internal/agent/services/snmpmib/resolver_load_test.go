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

// TestLoadWarnsAndRetriesOnUnreadableMIB épingle le comportement agrégé du
// chargement d'un dossier de MIB illisibles : un seul avertissement est émis
// (listant le nombre de fichiers en échec et les premiers noms), le détail
// par fichier est loggé en Debug, les chemins en échec ne sont pas mis en
// cache (ils sont donc réessayés au chargement suivant), et un dossier sans
// MIB valide produit un resolver inactif.
func TestLoadWarnsAndRetriesOnUnreadableMIB(t *testing.T) {
	var buf bytes.Buffer
	zl := zerolog.New(&buf)
	ml := logger.NewModuleLogger(&zl, "test.snmpmib")

	dir := t.TempDir()
	for _, name := range []string{"BROKEN-1", "BROKEN-2", "BROKEN-3"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not a mib\n"), 0o600); err != nil {
			t.Fatalf("écriture %s : %v", name, err)
		}
	}

	Load([]string{dir}, ml)

	warnCount := strings.Count(buf.String(), `"level":"warn"`)
	if warnCount != 1 {
		t.Errorf("attendu exactement 1 avertissement pour 3 fichiers illisibles, obtenu %d ; logs :\n%s", warnCount, buf.String())
	}

	var warnLine string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, `"level":"warn"`) {
			warnLine = line
			break
		}
	}
	if warnLine == "" {
		t.Fatalf("aucune ligne warn trouvée ; logs :\n%s", buf.String())
	}
	if !strings.Contains(warnLine, dir) {
		t.Errorf("la ligne warn ne mentionne pas le dossier %q : %s", dir, warnLine)
	}
	if !strings.Contains(warnLine, `"failed":3`) {
		t.Errorf("la ligne warn ne contient pas \"failed\":3 : %s", warnLine)
	}
	if !strings.Contains(warnLine, "BROKEN-1") {
		t.Errorf("la ligne warn ne liste pas au moins BROKEN-1 : %s", warnLine)
	}

	// Les chemins en échec ne sont pas mis en cache : un second chargement
	// doit réémettre l'avertissement.
	buf.Reset()
	Load([]string{dir}, ml)
	if !strings.Contains(buf.String(), `"level":"warn"`) {
		t.Errorf("attendu un nouvel avertissement au rechargement (échec non mis en cache) ; logs :\n%s", buf.String())
	}

	// Un dossier sans MIB valide produit un resolver inactif.
	r := Load([]string{dir}, ml)
	if _, ok := r.Resolve("1.3.6.1.4.1.99991.1"); ok {
		t.Errorf("Resolve doit échouer (resolver inactif) pour un dossier sans MIB valide")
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
