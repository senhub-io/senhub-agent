//go:build linux

package systemd

import (
	"testing"

	"senhub-agent.go/internal/agent/services/entity"
)

func observeCycles(t *testing.T, src *systemdEntitySource, cycles int) []entity.Observation {
	t.Helper()
	var out []entity.Observation
	for i := 0; i < cycles; i++ {
		obs, ok := src.Observe()
		if !ok {
			t.Fatalf("cycle %d: Observe not ready", i)
		}
		out = append(out, obs)
	}
	return out
}

func hasRekeySameAs(obs entity.Observation) bool {
	for _, rel := range obs.Relations {
		if rel.Type == entity.RelSameAs && rel.Attributes["toise.relationship.basis"] == "rekey" {
			return true
		}
	}
	return false
}

func TestRekeyFreshInstallNoSameAs(t *testing.T) {
	dir := t.TempDir()
	if _, err := entity.DecideIdentityMigrations(dir, false); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(entity.ResetIdentityMigrations)

	src := newEntitySource("web-01")
	src.setUnits([]hostServiceUnit{{Name: "nginx.service", ActiveState: "active", UnitFileState: "enabled"}}, "host-123", "web-01")
	for i, obs := range observeCycles(t, src, entity.RekeyAnnounceCycles+2) {
		if hasRekeySameAs(obs) {
			t.Fatalf("cycle %d: same_as basis=rekey under a fresh decision", i)
		}
	}
}

func TestRekeyMigrateDecisionAnnouncesSameAs(t *testing.T) {
	dir := t.TempDir()
	if _, err := entity.DecideIdentityMigrations(dir, true); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(entity.ResetIdentityMigrations)

	src := newEntitySource("web-01")
	src.setUnits([]hostServiceUnit{{Name: "nginx.service", ActiveState: "active", UnitFileState: "enabled"}}, "host-123", "web-01")
	found := false
	for _, obs := range observeCycles(t, src, entity.RekeyAnnounceCycles+2) {
		if hasRekeySameAs(obs) {
			found = true
		}
	}
	if !found {
		t.Error("no same_as basis=rekey under a migrate decision")
	}
}
