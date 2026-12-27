package snmppoll

import (
	"os"
	"path/filepath"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

// TestSnmpPollTypeAutoResolvesFromMIB épingle le comportement de `type: auto` :
// le type est résolu depuis la MIB (Counter32 -> counter, Gauge32 -> gauge),
// un type explicite reste prioritaire sur la MIB, le défaut (gauge) est
// inchangé sans `auto`, et un OID non résolu en mode `auto` retombe sur gauge
// sans faire échouer la construction de la sonde.
func TestSnmpPollTypeAutoResolvesFromMIB(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "TEST-SENHUBPOLL-MIB"), []byte(testProbeMIB), 0o600); err != nil {
		t.Fatalf("failed to write MIB file: %v", err)
	}

	cfg := map[string]interface{}{
		"target":    "192.0.2.10",
		"mib_paths": []interface{}{dir},
		"custom_mappings": []interface{}{
			map[string]interface{}{"oid": "1.3.6.1.4.1.99992.10", "metric": "pkts", "type": "auto"},
			map[string]interface{}{"oid": "1.3.6.1.4.1.99992.11", "metric": "ld", "type": "auto"},
			map[string]interface{}{"oid": "1.3.6.1.4.1.99992.11", "metric": "ld2", "type": "counter"},
			map[string]interface{}{"oid": "1.3.6.1.4.1.99992.11", "metric": "ld3"},
			map[string]interface{}{"oid": "1.3.6.1.4.1.99992.99", "metric": "unk", "type": "auto"},
		},
	}

	probe, err := NewSnmpPollProbe(cfg, logger.NewLogger(&cliArgs.ParsedArgs{}))
	if err != nil {
		t.Fatalf("NewSnmpPollProbe returned error: %v", err)
	}

	p := probe.(*snmppollProbe)

	want := []metricKind{
		kindCounter, // idx0: Counter32 depuis la MIB
		kindGauge,   // idx1: Gauge32 depuis la MIB
		kindCounter, // idx2: type explicite prioritaire sur la MIB
		kindGauge,   // idx3: défaut, pas d'auto
		kindGauge,   // idx4: OID non résolu -> repli gauge
	}

	for i, w := range want {
		if got := p.cfg.Custom[i].Kind; got != w {
			t.Errorf("custom mapping %d: Kind = %q, want %q", i, got, w)
		}
	}
}
