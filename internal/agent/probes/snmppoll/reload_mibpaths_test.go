package snmppoll

import (
	"os"
	"path/filepath"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

// TestSnmpPollReloadKeepsResolvingMibPaths épingle le comportement de
// reconstruction d'une sonde snmp_poll qui résout des noms depuis des
// mib_paths : après un rechargement de configuration, la sonde est
// reconstruite et la résolution des custom_mappings doit à nouveau
// aboutir. Avant le correctif, la seconde construction obtenait un
// resolver désactivé et échouait.
func TestSnmpPollReloadKeepsResolvingMibPaths(t *testing.T) {
	base := logger.NewLogger(&cliArgs.ParsedArgs{})

	dir := t.TempDir()
	mibFile := filepath.Join(dir, "TEST-SENHUBPOLL-MIB")
	if err := os.WriteFile(mibFile, []byte(testProbeMIB), 0o600); err != nil {
		t.Fatalf("écriture de la MIB de test: %v", err)
	}

	cfg := map[string]interface{}{
		"target":    "192.0.2.10",
		"mib_paths": []interface{}{dir},
		"custom_mappings": []interface{}{
			map[string]interface{}{
				"oid": "1.3.6.1.4.1.99992.7",
			},
		},
	}

	// Première construction (démarrage initial).
	_, err := NewSnmpPollProbe(cfg, base)
	if err != nil {
		t.Fatalf("première construction de la sonde: %v", err)
	}

	// Seconde construction avec la même configuration : simule le
	// rechargement de configuration qui reconstruit la sonde.
	probe2, err := NewSnmpPollProbe(cfg, base)
	if err != nil {
		t.Fatalf("la sonde snmp_poll ne redémarre pas après rechargement de configuration (bug corrigé): %v", err)
	}

	// Le custom mapping doit avoir son nom résolu depuis la MIB chargée.
	p, ok := probe2.(*snmppollProbe)
	if !ok {
		t.Fatalf("sonde de type inattendu: %T", probe2)
	}
	if len(p.cfg.Custom) == 0 {
		t.Fatalf("aucun custom mapping résolu")
	}
	if got := p.cfg.Custom[0].Metric; got != "pollScalar" {
		t.Fatalf("metric résolu = %q, attendu %q", got, "pollScalar")
	}
}

// TestSnmpPollMibsOnlyReloadUnaffected épingle le fait qu'une sonde
// snmp_poll configurée uniquement avec des mibs intégrés ne charge
// aucun dossier de mib_paths : sa reconstruction après rechargement
// de configuration n'est pas concernée par la résolution de noms.
func TestSnmpPollMibsOnlyReloadUnaffected(t *testing.T) {
	base := logger.NewLogger(&cliArgs.ParsedArgs{})

	cfg := map[string]interface{}{
		"target": "192.0.2.10",
		"mibs":   []interface{}{"mib-2"},
	}

	if _, err := NewSnmpPollProbe(cfg, base); err != nil {
		t.Fatalf("première construction de la sonde mibs-only: %v", err)
	}

	if _, err := NewSnmpPollProbe(cfg, base); err != nil {
		t.Fatalf("seconde construction de la sonde mibs-only après rechargement: %v", err)
	}
}
