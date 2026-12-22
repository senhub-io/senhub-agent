//go:build windows

package auto_update

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aead.dev/minisign"
	"golang.org/x/sys/windows/svc/mgr"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
)

// TestApplyMsiUpdate_WritesPendingMarkerBeforeLaunch pins that the boot
// guard's marker exists, with the right contents, before msiexec can run.
func TestApplyMsiUpdate_WritesPendingMarkerBeforeLaunch(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())

	priv := withSigningKey(t)
	body := msiFixtureBody()
	sig := minisign.Sign(priv, body)
	srv := serveMSI(body, sig, true)
	defer srv.Close()

	au := newSigningTestUpdater(t, srv)
	au.stateDir = t.TempDir()
	var sawMarker bool
	au.launchInstaller = func(_, _ string) error {
		data, err := os.ReadFile(filepath.Join(au.stateDir, pendingFileName))
		if err != nil {
			t.Errorf("pending marker missing at launch: %v", err)
			return nil
		}
		var marker pendingUpdate
		if err := json.Unmarshal(data, &marker); err != nil {
			t.Errorf("parse marker at launch: %v", err)
			return nil
		}
		sawMarker = true
		if marker.FromVersion != cliArgs.Version {
			t.Errorf("marker from_version = %q, want %q", marker.FromVersion, cliArgs.Version)
		}
		if marker.ToVersion != "9.9.9" {
			t.Errorf("marker to_version = %q, want 9.9.9", marker.ToVersion)
		}
		if marker.BootAttempts != 0 {
			t.Errorf("marker boot_attempts = %d, want 0", marker.BootAttempts)
		}
		return nil
	}

	if err := au.applyMsiUpdate(srv.URL+"/dl/agent.msi", "9.9.9"); err != nil {
		t.Fatalf("applyMsiUpdate: %v", err)
	}
	if !sawMarker {
		t.Error("launcher was never called")
	}
}

// TestApplyMsiUpdate_LaunchFailureRemovesMarker pins that a launch that
// failed after the marker was written leaves no marker behind.
func TestApplyMsiUpdate_LaunchFailureRemovesMarker(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())

	priv := withSigningKey(t)
	body := msiFixtureBody()
	sig := minisign.Sign(priv, body)
	srv := serveMSI(body, sig, true)
	defer srv.Close()

	au := newSigningTestUpdater(t, srv)
	au.stateDir = t.TempDir()
	au.launchInstaller = func(_, _ string) error { return errors.New("boom") }

	if err := au.applyMsiUpdate(srv.URL+"/dl/agent.msi", "9.9.9"); err == nil {
		t.Fatal("applyMsiUpdate succeeded despite a launch failure")
	}
	if _, err := os.Stat(filepath.Join(au.stateDir, pendingFileName)); err == nil {
		t.Error("pending marker left behind after a launch failure")
	}
}

// TestApplyMsiUpdate_MarkerWriteFailureBlocksLaunch pins that a marker that
// cannot be written stops the launch: no boot guard, no msiexec.
func TestApplyMsiUpdate_MarkerWriteFailureBlocksLaunch(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())

	priv := withSigningKey(t)
	body := msiFixtureBody()
	sig := minisign.Sign(priv, body)
	srv := serveMSI(body, sig, true)
	defer srv.Close()

	au := newSigningTestUpdater(t, srv)
	// A regular file where the state directory should be makes every marker
	// write fail.
	stateFile := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(stateFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	au.stateDir = stateFile
	var launched atomic.Int32
	au.launchInstaller = func(_, _ string) error { launched.Add(1); return nil }

	err := au.applyMsiUpdate(srv.URL+"/dl/agent.msi", "9.9.9")
	if err == nil || !strings.Contains(err.Error(), "recording the pending update") {
		t.Fatalf("expected a pending-update error, got %v", err)
	}
	if launched.Load() != 0 {
		t.Error("installer launched despite the marker write failure")
	}
}

// TestLaunchMsiRollback_StagesAndVerifies pins that a rollback downloads the
// previous version's MSI from the registry, verifies its signature and hands
// the staged path to the launcher; a tampered body never reaches it.
func TestLaunchMsiRollback_StagesAndVerifies(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())

	for _, tc := range []struct {
		name       string
		tampered   bool
		wantLaunch bool
	}{
		{name: "signed", wantLaunch: true},
		{name: "tampered", tampered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			priv := withSigningKey(t)
			body := msiFixtureBody()
			sig := minisign.Sign(priv, body)
			served := body
			if tc.tampered {
				served = append([]byte(nil), body...)
				served[0] ^= 0xff
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, ".minisig"):
					_, _ = w.Write(sig)
				case strings.HasSuffix(r.URL.Path, ".msi"):
					w.Header().Set("Content-Type", "application/octet-stream")
					_, _ = w.Write(served)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			au := newSigningTestUpdater(t, srv)
			au.stateDir = t.TempDir()
			au.configSource = newMockConfiguration("", `{"agent":{"registry_url":"`+srv.URL+`"}}`)
			au.readMsiVersion = func(string) (string, error) { return "0.7.1", nil }
			var gotPath string
			au.launchRollback = func(msiPath, _ string) error {
				gotPath = msiPath
				return nil
			}

			err := au.launchMsiRollback("0.7.1")
			if tc.wantLaunch {
				if err != nil {
					t.Fatalf("launchMsiRollback: %v", err)
				}
				if gotPath == "" {
					t.Fatal("launchRollback was not called")
				}
				if _, err := os.Stat(gotPath); err != nil {
					t.Errorf("staged MSI missing: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("a tampered MSI passed verification")
			}
			if gotPath != "" {
				t.Error("launchRollback was called for a tampered MSI")
			}
			if !strings.Contains(err.Error(), "signature") {
				t.Errorf("tampered MSI refused for another reason: %v", err)
			}
		})
	}
}

// TestRecoveryNeedsRestore pins the decision table of the service restart
// policy check.
func TestRecoveryNeedsRestore(t *testing.T) {
	restart := func(d time.Duration) mgr.RecoveryAction {
		return mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: d}
	}
	good := []mgr.RecoveryAction{restart(10 * time.Second), restart(10 * time.Second), restart(10 * time.Second)}
	slow := []mgr.RecoveryAction{restart(60 * time.Second), restart(10 * time.Second), restart(10 * time.Second)}
	cases := []struct {
		name    string
		actions []mgr.RecoveryAction
		reset   uint32
		want    bool
	}{
		{name: "empty actions", actions: nil, reset: 86400, want: true},
		{name: "three restarts at 10s", actions: good, reset: 86400, want: false},
		{name: "two actions", actions: good[:2], reset: 86400, want: true},
		{name: "delay 60s", actions: slow, reset: 86400, want: true},
		{name: "reset 0", actions: good, reset: 0, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recoveryNeedsRestore(tc.actions, tc.reset); got != tc.want {
				t.Errorf("recoveryNeedsRestore = %v, want %v", got, tc.want)
			}
		})
	}
}

// An older, genuinely signed MSI served under the requested version's URL
// is refused before msiexec: the signature does not name the version, the
// ProductVersion inside the verified file does.
func TestApplyMsiUpdate_RefusesAnotherVersion(t *testing.T) {
	t.Setenv("ProgramData", t.TempDir())
	agentstate.ResetUpdateRejectedForTest()
	t.Cleanup(agentstate.ResetUpdateRejectedForTest)

	priv := withSigningKey(t)
	body := msiFixtureBody()
	srv := serveMSI(body, minisign.Sign(priv, body), true)
	defer srv.Close()

	au := newSigningTestUpdater(t, srv)
	au.stateDir = t.TempDir()
	au.readMsiVersion = func(string) (string, error) { return "0.7.3", nil }
	au.launchInstaller = func(string, string) error { t.Fatal("an MSI of another version was launched"); return nil }

	if err := au.applyMsiUpdate(srv.URL+"/dl/agent.msi", "9.9.9"); err == nil {
		t.Fatal("applyMsiUpdate accepted an MSI of another version")
	}
	if got := agentstate.GetUpdateRejectedByReason()["version_mismatch"]; got != 1 {
		t.Errorf("version_mismatch = %d, want 1", got)
	}
	if _, err := os.Stat(filepath.Join(au.stateDir, pendingFileName)); !os.IsNotExist(err) {
		t.Errorf("pending marker written for a refused MSI: %v", err)
	}
}

// TestApplyMsiUpdate_StopsWhenTheSettingChanged verifies that an MSI update stops when automatic updates are disabled while a request is being answered.
func TestApplyMsiUpdate_StopsWhenTheSettingChanged(t *testing.T) {
	for _, suffix := range []string{".msi", ".msi.minisig"} {
		t.Run(suffix, func(t *testing.T) {
			t.Setenv("ProgramData", t.TempDir())
			cleanUpdateState(t)
			agentstate.ResetUpdateRejectedForTest()

			priv := withSigningKey(t)
			body := msiFixtureBody()
			sig := minisign.Sign(priv, body)
			srv := serveMSI(body, sig, true)
			defer srv.Close()

			inner := srv.Config.Handler
			var lastPath atomic.Value
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lastPath.Store(r.URL.Path)
				if strings.HasSuffix(r.URL.Path, suffix) {
					SetDirective(&Directive{Auto: false})
				}
				inner.ServeHTTP(w, r)
			})

			au := newSigningTestUpdater(t, srv)
			au.stateDir = t.TempDir()
			au.scope = &checkScope{directive: CurrentDirective()}

			var launched atomic.Int32
			au.launchInstaller = func(msiPath, logPath string) error {
				launched.Add(1)
				return nil
			}

			err := au.applyMsiUpdate(srv.URL+"/dl/agent.msi", "9.9.9")
			if !errors.Is(err, errSettingChanged) {
				t.Fatalf("applyMsiUpdate() error = %v, want errSettingChanged", err)
			}
			if got := launched.Load(); got != 0 {
				t.Fatalf("launchInstaller called %d times, want 0", got)
			}
			path, _ := lastPath.Load().(string)
			if !strings.HasSuffix(path, suffix) {
				t.Fatalf("last requested path = %q, want suffix %q", path, suffix)
			}
			if _, statErr := os.Stat(filepath.Join(au.stateDir, pendingFileName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("pending marker remains or could not be checked: %v", statErr)
			}
			if got := len(agentstate.GetUpdateRejectedByReason()); got != 0 {
				t.Fatalf("update rejection reasons = %d, want 0", got)
			}
		})
	}
}

// TestLaunchMsiRollback_IsNotStoppedByAnUpdateSetting verifies rollback launch.
func TestLaunchMsiRollback_IsNotStoppedByAnUpdateSetting(t *testing.T) {
	cleanUpdateState(t)
	t.Setenv("ProgramData", t.TempDir())

	priv := withSigningKey(t)
	body := msiFixtureBody()
	sig := minisign.Sign(priv, body)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".minisig"):
			_, _ = w.Write(sig)
		case strings.HasSuffix(r.URL.Path, ".msi"):
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	au := newSigningTestUpdater(t, srv)
	au.stateDir = t.TempDir()
	au.configSource = newMockConfiguration("", `{"agent":{"registry_url":"`+srv.URL+`"}}`)
	au.readMsiVersion = func(string) (string, error) { return "0.7.1", nil }
	var launches int
	au.launchRollback = func(_, _ string) error {
		launches++
		return nil
	}
	au.scope = &checkScope{directive: nil}
	SetDirective(&Directive{Auto: false})

	if err := au.launchMsiRollback("0.7.1"); err != nil {
		t.Fatalf("launchMsiRollback: %v", err)
	}
	if launches != 1 {
		t.Fatalf("launchRollback called %d times, want 1", launches)
	}
}
