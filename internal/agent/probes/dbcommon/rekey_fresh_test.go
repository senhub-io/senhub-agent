package dbcommon

import (
	"testing"

	"senhub-agent.go/internal/agent/services/entity"
)

func TestRekeyAnnouncerFreshInstallStaysSilent(t *testing.T) {
	dir := t.TempDir()
	if _, err := entity.DecideIdentityMigrations(dir, false); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(entity.ResetIdentityMigrations)

	a := NewRekeyAnnouncer("mysql", "127.0.0.1", 3306, "h1")
	if a == nil {
		t.Fatal("no announcer for a host-scoped local db")
	}
	if _, ok := a.SameAs(); ok {
		t.Error("SameAs ok=true under a fresh decision, want false")
	}
}
