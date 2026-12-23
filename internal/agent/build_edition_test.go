package agent

import (
	"testing"

	"senhub-agent.go/internal/agent/extensionhost"
	"senhub-agent.go/internal/agent/services/auto_update"
)

// TestBuildEditionOfThisRepository verifies that this repository builds as the OSS edition.
func TestBuildEditionOfThisRepository(t *testing.T) {
	if got := buildEdition(); got != auto_update.EditionOSS {
		t.Fatalf("buildEdition() = %v, want %v", got, auto_update.EditionOSS)
	}
}

// TestEditionsOfTheUpdaterMatchTheHost verifies that updater editions match host capabilities.
func TestEditionsOfTheUpdaterMatchTheHost(t *testing.T) {
	if got := extensionhost.Edition(func(string) bool { return false }); got != auto_update.EditionOSS {
		t.Errorf("Edition(false) = %v, want %v", got, auto_update.EditionOSS)
	}
	if got := extensionhost.Edition(func(string) bool { return true }); got != auto_update.EditionFull {
		t.Errorf("Edition(true) = %v, want %v", got, auto_update.EditionFull)
	}
}
