//go:build windows

package winservices

import (
	"testing"

	"senhub-agent.go/internal/agent/services/entity"
)

func TestRekeyFreshInstallNoSameAs(t *testing.T) {
	dir := t.TempDir()
	if _, err := entity.DecideIdentityMigrations(dir, false); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(entity.ResetIdentityMigrations)

	src := newEntitySource()
	src.setServices("host-1", "win-01", []serviceState{{name: "Spooler", state: stateRunning, startType: startAutomatic}})
	for i := 0; i < entity.RekeyAnnounceCycles+2; i++ {
		obs, ok := src.Observe()
		if !ok {
			t.Fatalf("cycle %d: Observe not ready", i)
		}
		for _, rel := range obs.Relations {
			if rel.Type == entity.RelSameAs {
				t.Fatalf("cycle %d: same_as relation under a fresh decision", i)
			}
		}
	}
}
