package auto_update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/ybbus/httpretry"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

const stoppedMsg = "Update check stopped"

type stepRegistry struct {
	*registryFake
	mu    sync.Mutex
	paths []string
}

func newStepRegistry(t *testing.T, suffix string, onStep func()) *stepRegistry {
	t.Helper()

	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.3", "0.7.2", "0.7.1"), nil)
	s := &stepRegistry{registryFake: f}
	inner := f.srv.Config.Handler
	matched := false
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		first := suffix != "" && !matched && strings.HasSuffix(r.URL.Path, suffix)
		if first {
			matched = true
		}
		s.mu.Unlock()

		if first && onStep != nil {
			onStep()
		}
		inner.ServeHTTP(w, r)
	})
	return s
}

func (s *stepRegistry) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *syncLog) count(msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Count(l.buf.String(), msg)
}

func (l *syncLog) level(level string) int {
	return l.count(`"level":"` + level + `"`)
}

func logTo(u fleetUpdater) *syncLog {
	out := &syncLog{}
	zlog := zerolog.New(out)
	u.logger = logger.NewModuleLogger((*logger.Logger)(&zlog), "service.auto_update.test")
	return out
}

type rootUpdater struct {
	asked     chan string
	onRequest func()
}

func (r *rootUpdater) Available() bool {
	return true
}

func (r *rootUpdater) Request(version string) error {
	if r.onRequest != nil {
		r.onRequest()
	}
	r.asked <- version
	return nil
}

func wantStopped(t *testing.T, u fleetUpdater, log *syncLog) {
	t.Helper()

	if installed(t, u) {
		t.Error("update was installed")
	}
	if status := CurrentStatus(); status != baselineStatus(u.stateDir) {
		t.Errorf("status = %+v, want %+v", status, baselineStatus(u.stateDir))
	}
	if n := log.count(stoppedMsg); n != 1 {
		t.Errorf("stopped message count = %d, want 1", n)
	}
	for _, level := range []string{"error", "warn"} {
		if n := log.level(level); n != 0 {
			t.Errorf("%s log count = %d, want 0", level, n)
		}
	}
	if rejected := agentstate.GetUpdateRejectedByReason(); len(rejected) != 0 {
		t.Errorf("rejected update reasons = %v, want none", rejected)
	}

	entries, err := os.ReadDir(filepath.Dir(u.target))
	if err != nil {
		t.Errorf("read target directory: %v", err)
		return
	}
	executable := filepath.Base(u.target)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			t.Errorf("dot entry left in target directory: %q", name)
			continue
		}
		if name != executable && !strings.HasPrefix(name, "senhub-agent") {
			t.Errorf("unexpected entry in target directory: %q", name)
		}
	}
}

type settingChange struct {
	name  string
	apply func(*testing.T, fleetUpdater)
}

func settingChanges() []settingChange {
	return []settingChange{
		{
			name: "hold",
			apply: func(_ *testing.T, u fleetUpdater) {
				SetDirective(&Directive{Auto: false})
			},
		},
		{
			name: "pause",
			apply: func(_ *testing.T, u fleetUpdater) {
				SetPaused(true)
			},
		},
		{
			name: "stop",
			apply: func(t *testing.T, u fleetUpdater) {
				if err := u.Shutdown(context.Background()); err != nil {
					t.Errorf("shutdown: %v", err)
				}
			},
		},
	}
}

func TestACheckStopsWhenItsSettingIsNoLongerInForce(t *testing.T) {
	steps := []struct {
		name   string
		suffix string
	}{
		{name: "releases.json", suffix: "releases.json"},
		{name: "releases.json.minisig", suffix: "releases.json.minisig"},
		{name: "zip", suffix: ".zip"},
		{name: "zip.minisig", suffix: ".zip.minisig"},
	}
	starts := []struct {
		name      string
		directive *Directive
	}{
		{
			name:      "server target",
			directive: &Directive{Auto: true, TargetVersion: "0.7.2"},
		},
		{name: "local file", directive: nil},
	}

	for _, start := range starts {
		for _, step := range steps {
			// On Linux the agent never installs by itself under the local file.
			noArchive := runtime.GOOS == "linux" && strings.HasPrefix(step.suffix, ".zip")
			if start.directive == nil && (step.suffix == "releases.json.minisig" || noArchive) {
				continue
			}
			for _, change := range settingChanges() {
				t.Run(start.name+"/"+step.name+"/"+change.name, func(t *testing.T) {
					cleanUpdateState(t)
					agentstate.ResetUpdateRejectedForTest()
					withRunningVersion(t, "0.7.1")
					withInstallKind(t, KindZip)

					var u fleetUpdater
					f := newStepRegistry(t, step.suffix, func() {
						change.apply(t, u)
					})
					u = f.updater(t, "windows", true)
					if change.name == "pause" {
						t.Cleanup(func() {
							SetPaused(false)
						})
					}

					log := logTo(u)
					directive := start.directive
					if directive != nil {
						d := *directive
						directive = &d
					}
					SetDirective(directive)

					if err := u.PeriodicalCheckForUpdate(); err != nil {
						t.Errorf("periodic check: %v", err)
					}
					requests := f.requests()
					if len(requests) == 0 {
						t.Fatal("no requests recorded")
					}
					if last := requests[len(requests)-1]; !strings.HasSuffix(last, step.suffix) {
						t.Errorf("last request = %q, want suffix %q", last, step.suffix)
					}
					wantStopped(t, u, log)
				})
			}
		}
	}
}

func TestTheRootUpdaterIsNotAskedOnceTheSettingChanged(t *testing.T) {
	for _, change := range settingChanges() {
		t.Run(change.name, func(t *testing.T) {
			cleanUpdateState(t)
			agentstate.ResetUpdateRejectedForTest()
			withRunningVersion(t, "0.7.1")
			withInstallKind(t, KindDeb)

			root := &rootUpdater{asked: make(chan string, 10)}
			RegisterPrivilegedInstaller(root)

			var u fleetUpdater
			f := newStepRegistry(t, "releases.json.minisig", func() {
				change.apply(t, u)
			})
			u = f.updater(t, "linux", true)
			if change.name == "pause" {
				t.Cleanup(func() {
					SetPaused(false)
				})
			}

			log := logTo(u)
			SetDirective(&Directive{Auto: true, TargetVersion: "0.7.2"})
			if err := u.PeriodicalCheckForUpdate(); err != nil {
				t.Errorf("periodic check: %v", err)
			}
			if n := len(root.asked); n != 0 {
				t.Errorf("root updater request count = %d, want 0", n)
			}
			requests := f.requests()
			if len(requests) == 0 {
				t.Fatal("no requests recorded")
			}
			if last := requests[len(requests)-1]; !strings.HasSuffix(last, "releases.json.minisig") {
				t.Errorf("last request = %q, want list signature", last)
			}
			wantStopped(t, u, log)
		})
	}
}
func TestANewTargetReplacesTheOneBeingChecked(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindDeb)

	var onStep func()
	registry := newStepRegistry(t, "releases.json.minisig", func() { onStep() })
	u := registry.updater(t, "linux", false)
	onStep = func() {
		SetDirective(&Directive{Auto: true, TargetVersion: "0.7.3", Revision: 2})
	}

	root := &rootUpdater{asked: make(chan string, 10)}
	RegisterPrivilegedInstaller(root)
	SetDirective(&Directive{Auto: true, TargetVersion: "0.7.2", Revision: 1})
	checked := make(chan struct{})
	setDirectiveHook(func() {
		u.checkAfterDirective()
		close(checked)
	})

	if err := u.PeriodicalCheckForUpdate(); err != nil {
		t.Fatalf("PeriodicalCheckForUpdate() error = %v", err)
	}

	select {
	case <-checked:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the directive hook")
	}
	setDirectiveHook(nil)

	select {
	case version := <-root.asked:
		if version != "0.7.3" {
			t.Fatalf("requested version = %q, want 0.7.3", version)
		}
	default:
		t.Fatal("no privileged installer request")
	}

	select {
	case version := <-root.asked:
		t.Fatalf("unexpected additional installer request for %q", version)
	default:
	}
}

func TestTheSameSettingAgainDoesNotStopACheck(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindDeb)

	directive := &Directive{Auto: true, TargetVersion: "0.7.2", Revision: 1}
	var onStep func()
	registry := newStepRegistry(t, "releases.json", func() { onStep() })
	u := registry.updater(t, "linux", false)
	onStep = func() {
		SetDirective(&Directive{Auto: true, TargetVersion: "0.7.2", Revision: 1})
		SetPaused(false)
	}

	root := &rootUpdater{asked: make(chan string, 10)}
	RegisterPrivilegedInstaller(root)
	log := logTo(u)
	SetDirective(directive)

	if err := u.PeriodicalCheckForUpdate(); err != nil {
		t.Fatalf("PeriodicalCheckForUpdate() error = %v", err)
	}

	select {
	case version := <-root.asked:
		if version != "0.7.2" {
			t.Fatalf("requested version = %q, want 0.7.2", version)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the privileged installer request")
	}

	if got := log.count(stoppedMsg); got != 0 {
		t.Fatalf("stopped log count = %d, want 0", got)
	}
}

func TestARequestAlreadyMadeIsNotInterrupted(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindDeb)

	registry := newStepRegistry(t, "", func() {})
	u := registry.updater(t, "linux", false)
	root := &rootUpdater{asked: make(chan string, 10)}
	root.onRequest = func() {
		SetDirective(&Directive{Auto: false})
	}
	RegisterPrivilegedInstaller(root)
	log := logTo(u)
	SetDirective(&Directive{Auto: true, TargetVersion: "0.7.2", Revision: 1})

	if err := u.PeriodicalCheckForUpdate(); err != nil {
		t.Fatalf("PeriodicalCheckForUpdate() error = %v", err)
	}

	select {
	case version := <-root.asked:
		if version != "0.7.2" {
			t.Fatalf("requested version = %q, want 0.7.2", version)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the privileged installer request")
	}

	if got := log.count(stoppedMsg); got != 0 {
		t.Fatalf("stopped log count = %d, want 0", got)
	}
}

func TestAStoppedCheckGivesItsRetryBack(t *testing.T) {
	tests := []struct {
		name         string
		hasOldRecord bool
	}{
		{name: "never used"},
		{name: "used for an older revision", hasOldRecord: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cleanUpdateState(t)
			withRunningVersion(t, "0.7.1")
			withInstallKind(t, KindZip)

			var onStep func()
			registry := newStepRegistry(t, ".zip", func() { onStep() })
			u := registry.updater(t, "windows", true)
			onStep = func() {
				SetDirective(&Directive{Auto: false})
			}
			log := logTo(u)

			if err := os.MkdirAll(u.stateDir, 0o700); err != nil {
				t.Fatalf("MkdirAll() error = %v", err)
			}
			err := u.rollbackEnvFor(u.target).writeRolledBackRecord(RolledBackRecord{
				FailedVersion:   "0.7.2",
				RestoredVersion: "0.7.1",
				Outcome:         OutcomeRestored,
			})
			if err != nil {
				t.Fatalf("writeRolledBackRecord() error = %v", err)
			}

			recordPath := filepath.Join(u.stateDir, retryConsumedFileName)
			var oldRecord []byte
			if test.hasOldRecord {
				oldRecord, err = json.Marshal(retryConsumed{Revision: 1, Version: "0.7.2"})
				if err != nil {
					t.Fatalf("json.Marshal() error = %v", err)
				}
				if err := os.WriteFile(recordPath, oldRecord, 0o600); err != nil {
					t.Fatalf("WriteFile() error = %v", err)
				}
			}

			SetDirective(&Directive{
				Auto:          true,
				TargetVersion: "0.7.2",
				Retry:         true,
				Revision:      2,
			})

			if err := u.PeriodicalCheckForUpdate(); err != nil {
				t.Fatalf("PeriodicalCheckForUpdate() error = %v", err)
			}
			wantStopped(t, u, log)

			archiveRequested := false
			for _, path := range registry.requests() {
				if len(path) >= len(".zip") && path[len(path)-len(".zip"):] == ".zip" {
					archiveRequested = true
					break
				}
			}
			if !archiveRequested {
				t.Fatal("archive was not requested")
			}
			if installed(t, u) {
				t.Fatal("update was installed after the check was stopped")
			}

			if !test.hasOldRecord {
				if _, err := os.Stat(recordPath); err == nil {
					t.Fatal("retry consumed record exists, want it removed")
				} else if !os.IsNotExist(err) {
					t.Fatalf("Stat() error = %v", err)
				}
				return
			}

			gotRecord, err := os.ReadFile(recordPath) // #nosec G304 -- path in a test directory
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}
			if string(gotRecord) != string(oldRecord) {
				t.Fatalf("retry consumed record = %q, want original %q", gotRecord, oldRecord)
			}
		})
	}
}

func TestAStoppedUpdaterStartsNoCheck(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindZip)

	registry := newStepRegistry(t, "", func() {})
	u := registry.updater(t, "windows", true)

	if err := u.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	u.onConfigChange("test")
	_ = u.PeriodicalCheckForUpdate()

	if got := registry.requests(); len(got) != 0 {
		t.Fatalf("requests after shutdown = %v, want none", got)
	}
}

// TestTheClientDoesNotRetryOnceTheSettingChanged verifies retry cancellation.
func TestTheClientDoesNotRetryOnceTheSettingChanged(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")

	var a *autoUpdate
	requestCount := 0
	backoffCount := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		if requestCount == 1 {
			SetDirective(&Directive{Auto: false})
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := httpretry.NewCustomClient(
		srv.Client(),
		httpretry.WithMaxRetryCount(3),
		httpretry.WithBackoffPolicy(func(int) time.Duration {
			backoffCount++
			return 0
		}),
	)
	cfg := newMockConfiguration("", `{"agent":{"version":"latest","registry_url":"`+srv.URL+`","update_enabled":true}}`)
	a = newTestAutoUpdate(cfg, client)
	a.stateDir = t.TempDir()
	SetDirective(&Directive{Auto: true, TargetVersion: "0.7.2", Revision: 1})

	_ = a.PeriodicalCheckForUpdate()

	if requestCount != 1 {
		t.Fatalf("request count = %d, want 1", requestCount)
	}
	if backoffCount != 1 {
		t.Fatalf("backoff policy call count = %d, want 1", backoffCount)
	}
}

// TestAStoppedCheckIsNeverReportedAsAFailure checks that stopped checks stay neutral.
func TestAStoppedCheckIsNeverReportedAsAFailure(t *testing.T) {
	cleanUpdateState(t)
	before := Status{State: StateDownloading, Target: "0.7.2"}
	setStatus(before)

	reportFailure("0.7.2", fail(ReasonDownload, fmt.Errorf("downloading: %w", errSettingChanged)))
	if got := CurrentStatus(); got != before {
		t.Fatalf("CurrentStatus() = %+v, want %+v", got, before)
	}

	reportFailure("0.7.2", fail(ReasonDownload, errors.New("no route")))
	want := Status{State: StateFailed, Target: "0.7.2", Reason: ReasonDownload}
	if got := CurrentStatus(); got != want {
		t.Fatalf("CurrentStatus() = %+v, want %+v", got, want)
	}
}

// TestACheckOfAVersionRangeStopsBetweenItsRequests checks that only one request is made.
func TestACheckOfAVersionRangeStopsBetweenItsRequests(t *testing.T) {
	cleanUpdateState(t)
	agentstate.ResetUpdateRejectedForTest()
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindZip)
	var u fleetUpdater
	f := newStepRegistry(t, "metadata.json", func() { SetDirective(&Directive{Auto: false}) })
	u = f.updater(t, "windows", true)
	u.configSource = newMockConfiguration("", `{"agent":{"version":"~> 0.7.3","registry_url":"`+f.srv.URL+`","update_enabled":true}}`)
	log := logTo(u)

	if err := u.PeriodicalCheckForUpdate(); err != nil {
		t.Fatalf("PeriodicalCheckForUpdate() error = %v, want nil", err)
	}
	if got := len(f.requests()); got != 1 {
		t.Fatalf("request count = %d, want 1", got)
	}
	wantStopped(t, u, log)
}

// TestTheBetaListIsNotRequestedOnceTheSettingChanged verifies beta requests stop.
func TestTheBetaListIsNotRequestedOnceTheSettingChanged(t *testing.T) {
	tests := []struct {
		name  string
		start *Directive
		step  string
	}{
		{
			name:  "server target",
			start: &Directive{Auto: true},
			step:  "releases.json.minisig",
		},
		{
			name: "local file",
			step: "releases.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cleanUpdateState(t)
			agentstate.ResetUpdateRejectedForTest()
			withRunningVersion(t, "0.7.1")
			withInstallKind(t, KindZip)
			f := newStepRegistry(t, tt.step, func() {
				SetDirective(&Directive{Auto: false})
			})
			u := f.updater(t, "windows", true)
			u.configSource = newMockConfiguration("", `{"agent":{"version":"latest","include_beta":true,"registry_url":"`+f.srv.URL+`","update_enabled":true}}`)
			log := logTo(u)
			SetDirective(tt.start)
			if err := u.PeriodicalCheckForUpdate(); err != nil {
				t.Fatalf("PeriodicalCheckForUpdate: %v", err)
			}
			requests := f.requests()
			if len(requests) == 0 {
				t.Fatalf("no requests; want one ending in %q", tt.step)
			}
			if got := requests[len(requests)-1]; !strings.HasSuffix(got, tt.step) {
				t.Errorf("last request = %q, want suffix %q", got, tt.step)
			}
			wantStopped(t, u, log)
		})
	}
}
