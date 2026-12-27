package snmptrap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosnmp/gosnmp"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/services/snmpmib"
)

// TestTrapNamesSurviveReload épingle le fait qu'un récepteur snmp_trap
// reconstruit après un rechargement de configuration continue de nommer
// les OID des varbind depuis ses mib_paths : la seconde résolution des
// mêmes chemins doit rester fonctionnelle et ne pas retomber en OID
// numériques dans les clés d'attributs du log record.
func TestTrapNamesSurviveReload(t *testing.T) {
	dir := t.TempDir()

	fixture := `TEST-SENHUBTRAP-MIB DEFINITIONS ::= BEGIN
trapRoot   OBJECT IDENTIFIER ::= { 1 3 6 1 4 1 99992 }
trapScalar OBJECT IDENTIFIER ::= { trapRoot 7 }
END
`
	if err := os.WriteFile(filepath.Join(dir, "TEST-SENHUBTRAP-MIB"), []byte(fixture), 0o600); err != nil {
		t.Fatalf("écriture de la fixture MIB: %v", err)
	}

	log := logger.NewModuleLogger(logger.NewLogger(&cliArgs.ParsedArgs{}), "test.snmptrap")

	// Démarrage initial : enregistre l'arc.
	r1 := snmpmib.Load([]string{dir}, log)

	// Rechargement : la sonde est reconstruite avec les mêmes chemins.
	r2 := snmpmib.Load([]string{dir}, log)

	_ = r1

	pkt := &gosnmp.SnmpPacket{
		Version: gosnmp.Version2c,
		Variables: []gosnmp.SnmpPDU{
			{
				Name:  ".1.3.6.1.4.1.99992.7",
				Type:  gosnmp.Integer,
				Value: 3,
			},
		},
	}

	rec := packetToLogRecord(pkt, "10.0.0.9", "trap_rx", r2)

	if _, ok := rec.Attributes["varbind.trapScalar"]; !ok {
		t.Errorf("le nom de l'OID est perdu après rechargement (le bug): rec.Attributes = %v", rec.Attributes)
	}

	if _, ok := rec.Attributes["varbind.1.3.6.1.4.1.99992.7"]; ok {
		t.Errorf("la clé numérique varbind.1.3.6.1.4.1.99992.7 ne doit pas être présente: rec.Attributes = %v", rec.Attributes)
	}
}
