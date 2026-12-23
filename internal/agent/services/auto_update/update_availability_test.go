package auto_update

import (
	"testing"

	"github.com/ybbus/httpretry"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/testUtils"
)

func TestAutoUpdate_UpdateAvailabilityTracksResolvedRelease(t *testing.T) {
	agentstate.ResetUpdateAvailabilityForTest()
	t.Cleanup(agentstate.ResetUpdateAvailabilityForTest)

	versionServer := testUtils.GetTestHTTPServerWithURLPath(NewAutoUpdateVersionRoutes([][2]string{{"1.0.0"}, {"1.1.0"}, {"latest", "1.1.0"}}))
	defer versionServer.Server.Close()

	oldVersion := cliArgs.Version
	t.Cleanup(func() { cliArgs.Version = oldVersion })

	au := &autoUpdate{
		configSource:   newMockConfiguration("http://localhost:8000", `{ "agent": {} }`),
		logger:         createTestModuleLogger(),
		httpClient:     httpretry.NewDefaultClient(),
		archiveBase:    archiveFull,
		operatorDriven: true,
		dryRun:         true,
	}

	cliArgs.Version = "1.0.0"
	if _, err := au.Update("latest", versionServer.URL); err != nil {
		t.Fatalf("Update returned error: %v", err)
	}
	offered, newer, known := agentstate.GetUpdateAvailability()
	if !known || offered != "1.1.0" || !newer {
		t.Fatalf("availability after update check = (%q, %v, %v), want (\"1.1.0\", true, true)", offered, newer, known)
	}

	agentstate.ResetUpdateAvailabilityForTest()
	cliArgs.Version = "1.1.0"
	if _, err := au.Update("latest", versionServer.URL); err != nil {
		t.Fatalf("Update returned error: %v", err)
	}
	offered, newer, known = agentstate.GetUpdateAvailability()
	if !known || offered != "1.1.0" || newer {
		t.Fatalf("availability after up-to-date check = (%q, %v, %v), want (\"1.1.0\", false, true)", offered, newer, known)
	}
}
