//go:build windows

package auto_update

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"aead.dev/minisign"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// serveSignedMsi serves a signed MSI fixture and records MSI request paths.
func serveSignedMsi(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()

	key := withSigningKey(t)
	body := msiFixtureBody()
	var mu sync.Mutex
	var requested []string

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".msi"):
			mu.Lock()
			requested = append(requested, r.URL.Path)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="server-name.msi"`)
			_, _ = w.Write(body)
		case strings.HasSuffix(r.URL.Path, ".minisig"):
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(minisign.Sign(key, body))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), requested...)
	}
}

// newEditionMsiUpdater builds an updater for an edition-specific MSI test.
func newEditionMsiUpdater(t *testing.T, srv *httptest.Server, base string) *autoUpdate {
	t.Helper()

	u := newSigningTestUpdater(t, srv)
	u.archiveBase = base
	u.stateDir = t.TempDir()
	u.configSource = newMockConfiguration("", `{"agent":{"registry_url":"`+srv.URL+`"}}`)
	u.readMsiVersion = func(string) (string, error) {
		return "0.7.1", nil
	}
	return u
}

// TestMsiRollbackKeepsTheEdition verifies rollback downloads and launches the same edition.
func TestMsiRollbackKeepsTheEdition(t *testing.T) {
	cleanUpdateState(t)
	t.Setenv("ProgramData", t.TempDir())

	for _, base := range []string{archiveOSS, archiveFull} {
		base := base
		t.Run(base, func(t *testing.T) {
			cleanUpdateState(t)
			t.Setenv("ProgramData", t.TempDir())

			srv, requestedPaths := serveSignedMsi(t)
			withArchiveBaseReader(t, func(string) (string, error) {
				return base, nil
			})
			u := newEditionMsiUpdater(t, srv, base)

			rollbackCalls := 0
			u.launchRollback = func(msiPath, logPath string) error {
				rollbackCalls++
				return nil
			}

			if err := u.launchMsiRollback("0.7.1"); err != nil {
				t.Fatalf("launchMsiRollback() error = %v", err)
			}
			if rollbackCalls != 1 {
				t.Fatalf("launchRollback calls = %d, want 1", rollbackCalls)
			}

			want := "/download/0.7.1/" + base + "-0.7.1-" + runtime.GOARCH + ".msi"
			paths := requestedPaths()
			if len(paths) != 1 || paths[0] != want {
				t.Fatalf("MSI request paths = %v, want [%s]", paths, want)
			}
		})
	}
}

// TestMsiIsStagedUnderItsPublishedName checks that updates and rollbacks use the published MSI name.
func TestMsiIsStagedUnderItsPublishedName(t *testing.T) {
	for _, base := range []string{archiveOSS, archiveFull} {
		for _, rollback := range []bool{false, true} {
			name := base + "/update"
			if rollback {
				name = base + "/rollback"
			}
			t.Run(name, func(t *testing.T) {
				cleanUpdateState(t)
				t.Setenv("ProgramData", t.TempDir())
				srv, _ := serveSignedMsi(t)
				withArchiveBaseReader(t, func(string) (string, error) { return base, nil })
				u := newEditionMsiUpdater(t, srv, base)

				var recordedPath string
				u.launchInstaller = func(msiPath, logPath string) error {
					recordedPath = msiPath
					return nil
				}
				u.launchRollback = func(msiPath, logPath string) error {
					recordedPath = msiPath
					return nil
				}

				var err error
				if rollback {
					err = u.launchMsiRollback("0.7.1")
				} else {
					err = u.applyMsiUpdate(srv.URL+"/dl/other-name.msi", "0.7.1")
				}
				if err != nil {
					t.Fatalf("MSI launch failed: %v", err)
				}
				want := base + "-0.7.1-" + runtime.GOARCH + ".msi"
				if got := filepath.Base(recordedPath); got != want {
					t.Errorf("launched MSI name = %q, want %q", got, want)
				}
			})
		}
	}
}

// TestMsiVersionMustBeAVersion verifies that non-semantic versions are rejected before staging or launch.
func TestMsiVersionMustBeAVersion(t *testing.T) {
	for _, version := range []string{`..\..\x`, `0.7.1" & calc & "`, ""} {
		t.Run(fmt.Sprintf("%q", version), func(t *testing.T) {
			cleanUpdateState(t)
			t.Setenv("ProgramData", t.TempDir())
			srv, requested := serveSignedMsi(t)
			u := newEditionMsiUpdater(t, srv, archiveFull)
			rollbackLaunched := false
			u.launchRollback = func(_, _ string) error {
				rollbackLaunched = true
				return nil
			}

			err := u.launchMsiRollback(version)
			if err == nil || !strings.Contains(err.Error(), "is not a semantic version") {
				t.Fatalf("launchMsiRollback(%q) error = %v, want an error containing %q", version, err, "is not a semantic version")
			}
			if got := requested(); len(got) != 0 {
				t.Fatalf("requested() = %v, want no requests", got)
			}
			if rollbackLaunched {
				t.Fatal("launchRollback was called")
			}
		})
	}
}

// TestMsiOfAnotherEditionIsNeverLaunched verifies edition mismatches are rejected and cleaned up.
func TestMsiOfAnotherEditionIsNeverLaunched(t *testing.T) {
	cleanUpdateState(t)
	t.Setenv("ProgramData", t.TempDir())

	for _, operation := range []string{"update", "rollback"} {
		operation := operation
		for _, base := range []string{archiveOSS, archiveFull} {
			base := base
			t.Run(operation+"/"+base, func(t *testing.T) {
				cleanUpdateState(t)
				t.Setenv("ProgramData", t.TempDir())
				agentstate.ResetUpdateRejectedForTest()
				t.Cleanup(agentstate.ResetUpdateRejectedForTest)

				otherBase := archiveFull
				if base == archiveFull {
					otherBase = archiveOSS
				}

				srv, _ := serveSignedMsi(t)
				withArchiveBaseReader(t, func(string) (string, error) {
					return otherBase, nil
				})
				u := newEditionMsiUpdater(t, srv, base)

				installerCalls := 0
				rollbackCalls := 0
				u.launchInstaller = func(msiPath, logPath string) error {
					installerCalls++
					return nil
				}
				u.launchRollback = func(msiPath, logPath string) error {
					rollbackCalls++
					return nil
				}

				var err error
				if operation == "update" {
					err = u.applyMsiUpdate(srv.URL+"/dl/x.msi", "0.7.1")
				} else {
					err = u.launchMsiRollback("0.7.1")
				}
				if err == nil || !strings.Contains(err.Error(), "REJECTED") {
					t.Fatalf("operation error = %v, want an error containing REJECTED", err)
				}
				if installerCalls != 0 || rollbackCalls != 0 {
					t.Fatalf("launcher calls = installer %d, rollback %d; want none", installerCalls, rollbackCalls)
				}
				if got := agentstate.GetUpdateRejectedByReason()["edition_mismatch"]; got != 1 {
					t.Fatalf("edition_mismatch counter = %d, want 1", got)
				}

				entries, readErr := os.ReadDir(updateStagingBaseDir())
				if readErr != nil && !os.IsNotExist(readErr) {
					t.Fatalf("read update staging directory: %v", readErr)
				}
				if readErr == nil && len(entries) != 0 {
					t.Fatalf("update staging directory contains %d entries, want none", len(entries))
				}
			})
		}
	}
}
