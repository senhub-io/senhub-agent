package auto_update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

type rollbackFS interface {
	ReadFile(name string) ([]byte, error)
	WriteFileAtomic(name string, data []byte) error
	Remove(name string) error
	Rename(oldpath, newpath string) error
	Exists(name string) bool
}

type osRollbackFS struct{}

func (osRollbackFS) ReadFile(name string) ([]byte, error) {
	return os.ReadFile(name)
}

func (osRollbackFS) WriteFileAtomic(name string, data []byte) error {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(name)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp file: %w", err)
	}
	// The CLI that writes the marker runs as root and the daemon that reads it
	// does not; CreateTemp's 0600 would hide it from the daemon. The mode is
	// set on the open file, not by path: the directory belongs to the service
	// user, who could swap the name for a symbolic link while root runs.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("set mode on temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, name); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename temp file: %w", err)
	}
	return nil
}

func (osRollbackFS) Remove(name string) error {
	return os.Remove(name)
}

func (osRollbackFS) Rename(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}

func (osRollbackFS) Exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

const (
	pendingFileName    = "update-pending.json"
	rolledBackFileName = "update-rolled-back.json"
	maxBootAttempts    = 3
	rollbackWindow     = 10 * time.Minute
	confirmAfter       = 120 * time.Second
	// msiRollbackPending bounds how long a requested MSI rollback is left to
	// Windows Installer before the launch is attempted again.
	msiRollbackPending = 15 * time.Minute
	// msiApplyGrace is how long an launched MSI install may take before a
	// surviving process on the old version counts as a failed install.
	msiApplyGrace = 15 * time.Minute
)

type pendingUpdate struct {
	FromVersion  string    `json:"from_version"`
	ToVersion    string    `json:"to_version"`
	SwappedAt    time.Time `json:"swapped_at"`
	BootAttempts int       `json:"boot_attempts"`
}

type RolledBackRecord struct {
	FailedVersion   string    `json:"failed_version"`
	RestoredVersion string    `json:"restored_version"`
	RolledBackAt    time.Time `json:"rolled_back_at"`
	BootAttempts    int       `json:"boot_attempts"`
	Outcome         string    `json:"outcome"`
}

const (
	OutcomeRestored     = "restored"
	OutcomeNotPerformed = "not_performed"
	// OutcomeRequested marks a rollback the service asked the root update unit
	// to perform; the unit turns it into OutcomeRestored once it has installed
	// the previous version. On an MSI install it marks a rollback handed to
	// Windows Installer, turned into OutcomeRestored when the previous version
	// boots.
	OutcomeRequested = "requested"
	// OutcomeInstallFailed marks an MSI install that never applied: msiexec
	// was launched but the old version is still running past the grace period.
	OutcomeInstallFailed = "install_failed"
)

// msiRollbackLauncher holds the launcher of a rollback by previous MSI,
// registered by NewAutoUpdate on an MSI-managed install. It lives here, in a
// file without a build tag, so boot_guard.go can read it on every platform.
var msiRollbackLauncher atomic.Pointer[func(version string) error]

func registerMsiRollback(f func(version string) error) {
	if f == nil {
		msiRollbackLauncher.Store(nil)
		return
	}
	msiRollbackLauncher.Store(&f)
}

type rollbackEnv struct {
	fs       rollbackFS
	stateDir string
	binary   string
	version  string
	canSwap  bool
	now      func() time.Time
	log      *logger.ModuleLogger
	// msi is true on an MSI-managed install, where a rollback reinstalls the
	// previous MSI instead of swapping the binary back.
	msi bool
	// msiRollback launches the install of the previous MSI, or is nil when no
	// launcher is registered.
	msiRollback func(version string) error
}

type bootAction int

const (
	bootNone bootAction = iota
	bootTracking
	bootRolledBack
	bootRollbackNotPerformed
	// bootRollbackLaunched means the rollback was handed to Windows Installer:
	// the process keeps running because msiexec stops the service itself, and
	// exiting would make the service manager restart the failed version under
	// msiexec's feet.
	bootRollbackLaunched
)

func (e rollbackEnv) previousPath() string {
	return e.binary + ".previous"
}

func (e rollbackEnv) failedPath() string {
	return filepath.Join(filepath.Dir(e.binary), "."+filepath.Base(e.binary)+".failed")
}

func (e rollbackEnv) recordSwap(from, to string) error {
	return e.writePendingMarker(pendingUpdate{
		FromVersion:  canonicalVersion(from),
		ToVersion:    canonicalVersion(to),
		SwappedAt:    e.now(),
		BootAttempts: 0,
	})
}

func (e rollbackEnv) boot() bootAction {
	path := filepath.Join(e.stateDir, pendingFileName)
	data, err := e.fs.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			e.clearOperatorRestored()
			return bootNone
		}
		e.log.Warn().Err(err).Str("path", path).Msg("cannot read pending update marker")
		e.removePath(path)
		return bootNone
	}

	var marker pendingUpdate
	if err := json.Unmarshal(data, &marker); err != nil || marker.ToVersion == "" {
		if err != nil {
			e.log.Warn().Err(err).Str("path", path).Msg("corrupt pending update marker")
		} else {
			e.log.Warn().Str("path", path).Msg("pending update marker has no to_version")
		}
		e.removePath(path)
		return bootNone
	}

	if canonicalVersion(marker.ToVersion) != canonicalVersion(e.version) {
		// On an MSI install the previous version booting is what completes a
		// requested rollback: turn the record into OutcomeRestored. That
		// record is what holds the failed version back afterwards.
		if e.msi {
			if rec, rerr := readRolledBack(e.fs, e.stateDir); rerr == nil && rec != nil &&
				rec.Outcome == OutcomeRequested &&
				canonicalVersion(rec.RestoredVersion) == canonicalVersion(e.version) {
				rec.Outcome = OutcomeRestored
				if werr := e.writeRolledBackRecord(*rec); werr != nil {
					e.log.Warn().Err(werr).Msg("failed to write rolled-back record")
				}
				e.log.Info().
					Str("failed_version", rec.FailedVersion).
					Str("restored_version", rec.RestoredVersion).
					Msg("MSI rollback completed")
			}
		}
		e.log.Info().Str("path", path).Str("to_version", marker.ToVersion).Str("running_version", e.version).Msg("removing stale pending update marker")
		if rmErr := e.fs.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			e.log.Warn().Err(rmErr).Str("path", path).Msg("failed to remove stale pending update marker")
		}
		return bootNone
	}

	now := e.now()
	marker.BootAttempts++
	if err := e.writePendingMarker(marker); err != nil {
		e.log.Warn().Err(err).Str("path", path).Msg("failed to persist boot attempt")
	}

	if marker.BootAttempts < maxBootAttempts {
		return bootTracking
	}

	age := time.Duration(0)
	if !now.Before(marker.SwappedAt) {
		age = now.Sub(marker.SwappedAt)
	}
	if age > rollbackWindow {
		e.log.Warn().Str("path", path).Dur("age", age).Int("boot_attempts", marker.BootAttempts).Msg("pending update marker exceeded rollback window; removing without rollback")
		e.removePath(path)
		return bootNone
	}

	e.log.Error().
		Str("from_version", marker.FromVersion).
		Str("to_version", marker.ToVersion).
		Int("boot_attempts", marker.BootAttempts).
		Msg("update never confirmed; rolling back")

	record := RolledBackRecord{
		FailedVersion:   marker.ToVersion,
		RestoredVersion: marker.FromVersion,
		RolledBackAt:    now,
		BootAttempts:    marker.BootAttempts,
		Outcome:         OutcomeNotPerformed,
	}

	if e.msi {
		return e.msiBootRollback(marker, record, path, now)
	}

	if !e.canSwap {
		if e.requestRollbackThroughRoot(marker) {
			// The marker stays: the root unit reads it as the proof that the
			// boot guard of this update is still pending.
			record.Outcome = OutcomeRequested
			if err := e.writeRolledBackRecord(record); err != nil {
				e.log.Warn().Err(err).Msg("failed to write rolled-back record")
			}
			return bootRollbackNotPerformed
		}
		e.log.Error().
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Str("manual_restore", "sudo senhub-agent update "+marker.FromVersion).
			Msg("rollback not performed because daemon cannot swap its own binary")
		e.finishRollback(record, path)
		return bootRollbackNotPerformed
	}

	if !e.fs.Exists(e.previousPath()) {
		e.log.Error().
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Str("previous_path", e.previousPath()).
			Msg("rollback not performed because previous binary is missing")
		e.finishRollback(record, path)
		return bootRollbackNotPerformed
	}

	failed := e.failedPath()
	if e.fs.Exists(failed) {
		if err := e.fs.Remove(failed); err != nil {
			e.log.Warn().Err(err).Str("path", failed).Msg("failed to remove old failed binary; rollback cannot proceed")
			e.finishRollback(record, path)
			return bootRollbackNotPerformed
		}
	}

	if err := e.fs.Rename(e.binary, failed); err != nil {
		e.log.Error().Err(err).Str("path", failed).Msg("rollback not performed because binary could not be set aside")
		e.finishRollback(record, path)
		return bootRollbackNotPerformed
	}

	if err := e.fs.Rename(e.previousPath(), e.binary); err != nil {
		e.log.Error().Err(err).Str("path", e.binary).Msg("failed to rename previous binary into place; restoring original")
		if undoErr := e.fs.Rename(failed, e.binary); undoErr != nil {
			e.log.Error().Err(undoErr).Str("path", e.binary).Msg("failed to restore original binary after failed rollback")
		}
		e.finishRollback(record, path)
		return bootRollbackNotPerformed
	}

	record.Outcome = OutcomeRestored
	if err := e.writeRolledBackRecord(record); err != nil {
		e.log.Warn().Err(err).Str("path", filepath.Join(e.stateDir, rolledBackFileName)).Msg("failed to write rolled-back record")
	}
	e.removePath(path)
	return bootRolledBack
}

// msiBootRollback rolls a failed MSI update back by launching the install of
// the previous MSI. The pending marker is kept on a launch: msiexec stops the
// service itself, and the marker is the proof that the boot guard of the
// failed update is still pending until the previous version boots.
func (e rollbackEnv) msiBootRollback(marker pendingUpdate, record RolledBackRecord, pendingPath string, now time.Time) bootAction {
	rec, err := readRolledBack(e.fs, e.stateDir)
	if err != nil {
		e.log.Warn().Err(err).Msg("cannot read rolled-back record")
	}
	if rec != nil && rec.Outcome == OutcomeRequested &&
		canonicalVersion(rec.FailedVersion) == canonicalVersion(marker.ToVersion) &&
		now.Sub(rec.RolledBackAt) < msiRollbackPending {
		e.log.Info().
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Msg("MSI rollback already launched; waiting for Windows Installer")
		return bootRollbackLaunched
	}
	if rec != nil && canonicalVersion(rec.FailedVersion) == canonicalVersion(marker.FromVersion) {
		e.log.Error().
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Msg("rollback not performed: the version to return to already failed on this host")
		e.finishRollback(record, pendingPath)
		return bootRollbackNotPerformed
	}
	if e.msiRollback == nil || marker.FromVersion == "" {
		e.log.Error().
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Msg("rollback not performed: no MSI rollback available")
		e.finishRollback(record, pendingPath)
		return bootRollbackNotPerformed
	}
	if err := e.msiRollback(marker.FromVersion); err != nil {
		e.log.Error().Err(err).
			Str("from_version", marker.FromVersion).
			Str("to_version", marker.ToVersion).
			Msg("rollback not performed: launching the previous MSI failed")
		e.finishRollback(record, pendingPath)
		return bootRollbackNotPerformed
	}

	record.Outcome = OutcomeRequested
	if err := e.writeRolledBackRecord(record); err != nil {
		e.log.Warn().Err(err).Msg("failed to write rolled-back record")
	}
	e.log.Error().
		Str("from_version", marker.FromVersion).
		Str("to_version", marker.ToVersion).
		Msg("update never confirmed; previous MSI launched to roll back")
	return bootRollbackLaunched
}

// requestRollbackThroughRoot asks the root update unit for the version the
// failed update replaced, the same path an update takes. It declines when no
// such unit is available, and when the version to return to is itself the one
// that failed earlier, so two bad versions cannot swap places forever.
func (e rollbackEnv) requestRollbackThroughRoot(marker pendingUpdate) bool {
	installer := registeredPrivilegedInstaller()
	if installer == nil || marker.FromVersion == "" {
		return false
	}
	if rec, _ := readRolledBack(e.fs, e.stateDir); rec != nil && canonicalVersion(rec.FailedVersion) == canonicalVersion(marker.FromVersion) {
		e.log.Error().Str("from_version", marker.FromVersion).Str("to_version", marker.ToVersion).
			Msg("rollback not requested: the version to return to already failed to start on this host")
		return false
	}
	rb, ok := installer.(RollbackRequester)
	if !ok {
		return false
	}
	if err := rb.RequestRollback(); err != nil {
		e.log.Error().Err(err).Str("from_version", marker.FromVersion).Str("to_version", marker.ToVersion).
			Msg("rollback not requested: the root update unit refused the request")
		return false
	}
	e.log.Error().Str("from_version", marker.FromVersion).Str("to_version", marker.ToVersion).
		Msg("update never confirmed; rollback requested through the root update unit")
	return true
}

func (e rollbackEnv) cleanStop() error {
	path := filepath.Join(e.stateDir, pendingFileName)
	data, err := e.fs.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read pending update marker: %w", err)
	}

	var marker pendingUpdate
	if err := json.Unmarshal(data, &marker); err != nil || marker.ToVersion == "" {
		return nil
	}

	if canonicalVersion(marker.ToVersion) != canonicalVersion(e.version) {
		return nil
	}

	if marker.BootAttempts > 0 {
		marker.BootAttempts--
		if err := e.writePendingMarker(marker); err != nil {
			return fmt.Errorf("write pending update marker: %w", err)
		}
	}
	return nil
}

func (e rollbackEnv) stagedAwaitingRestart(candidate string) bool {
	path := filepath.Join(e.stateDir, pendingFileName)
	data, err := e.fs.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			e.log.Warn().Err(err).Str("path", path).Msg("cannot read pending update marker; a staged update may be applied again")
		}
		return false
	}

	var marker pendingUpdate
	if err := json.Unmarshal(data, &marker); err != nil || marker.ToVersion == "" {
		return false
	}

	return canonicalVersion(marker.ToVersion) == canonicalVersion(candidate) &&
		canonicalVersion(marker.ToVersion) != canonicalVersion(e.version)
}

// clearOperatorRestored drops a not-performed record once the running version
// is no longer the one that failed: the operator has done the rollback the
// record asked for. A restored record is kept, it is what holds the failed
// version back from the periodic check.
func (e rollbackEnv) clearOperatorRestored() {
	record, err := readRolledBack(e.fs, e.stateDir)
	if err != nil || record == nil || record.Outcome != OutcomeNotPerformed || record.FailedVersion == e.version {
		return
	}
	e.removePath(filepath.Join(e.stateDir, rolledBackFileName))
}

func (e rollbackEnv) confirm() error {
	path := filepath.Join(e.stateDir, pendingFileName)
	data, err := e.fs.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read pending update marker: %w", err)
	}

	var marker pendingUpdate
	if err := json.Unmarshal(data, &marker); err != nil || marker.ToVersion == "" {
		if err != nil {
			e.log.Warn().Err(err).Str("path", path).Msg("ignoring unreadable pending update marker during confirm")
		} else {
			e.log.Warn().Str("path", path).Msg("ignoring pending update marker with no to_version during confirm")
		}
		return nil
	}
	if canonicalVersion(marker.ToVersion) != canonicalVersion(e.version) {
		return nil
	}

	if err := e.fs.Remove(path); err != nil {
		return fmt.Errorf("remove pending update marker: %w", err)
	}

	rolledBackPath := filepath.Join(e.stateDir, rolledBackFileName)
	if e.fs.Exists(rolledBackPath) {
		if err := e.fs.Remove(rolledBackPath); err != nil {
			return fmt.Errorf("remove rolled-back record: %w", err)
		}
	}
	return nil
}

func (e rollbackEnv) skipsVersion(candidate string) (bool, *RolledBackRecord) {
	record, err := readRolledBack(e.fs, e.stateDir)
	if err != nil {
		e.log.Warn().Err(err).Str("path", filepath.Join(e.stateDir, rolledBackFileName)).Msg("cannot read rolled-back record")
		return false, nil
	}
	if record == nil {
		return false, nil
	}

	newer, err := shouldUpdateTo(record.FailedVersion, candidate)
	if err != nil {
		e.log.Warn().Err(err).Str("failed_version", record.FailedVersion).Str("candidate", candidate).Msg("cannot compare rolled-back version; failing closed")
		return true, record
	}
	if !newer {
		return true, record
	}
	return false, record
}

func ReadRolledBack(stateDir string) (*RolledBackRecord, error) {
	return readRolledBack(osRollbackFS{}, stateDir)
}

func readRolledBack(fs rollbackFS, stateDir string) (*RolledBackRecord, error) {
	path := filepath.Join(stateDir, rolledBackFileName)
	data, err := fs.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read rolled-back record: %w", err)
	}

	var record RolledBackRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("parse rolled-back record: %w", err)
	}
	return &record, nil
}

func (e rollbackEnv) writePendingMarker(marker pendingUpdate) error {
	data, err := json.Marshal(marker)
	if err != nil {
		return fmt.Errorf("marshal pending update marker: %w", err)
	}
	if err := e.fs.WriteFileAtomic(filepath.Join(e.stateDir, pendingFileName), data); err != nil {
		return fmt.Errorf("write pending update marker: %w", err)
	}
	return nil
}

func (e rollbackEnv) writeRolledBackRecord(record RolledBackRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal rolled-back record: %w", err)
	}
	if err := e.fs.WriteFileAtomic(filepath.Join(e.stateDir, rolledBackFileName), data); err != nil {
		return fmt.Errorf("write rolled-back record: %w", err)
	}
	return nil
}

func (e rollbackEnv) finishRollback(record RolledBackRecord, pendingPath string) {
	if err := e.writeRolledBackRecord(record); err != nil {
		e.log.Warn().Err(err).Str("path", filepath.Join(e.stateDir, rolledBackFileName)).Msg("failed to write rolled-back record")
	}
	e.removePath(pendingPath)
}

func (e rollbackEnv) removePath(path string) {
	if err := e.fs.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		e.log.Warn().Err(err).Str("path", path).Msg("failed to remove file")
	}
}

// nowFn returns the clock seam, or time.Now when it is not set.
func (a *autoUpdate) nowFn() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// msiAttemptFailed reports whether the last MSI was launched for this exact
// version and is older than the apply grace period without having applied.
func (a *autoUpdate) msiAttemptFailed(version string) bool {
	prev := a.lastMsiAttempt.Load()
	if prev == nil || prev.at.IsZero() {
		return false
	}
	if canonicalVersion(prev.version) != canonicalVersion(version) {
		return false
	}
	return a.nowFn().Sub(prev.at) > msiApplyGrace
}

// markMsiInstallFailed records that an MSI handed to msiexec never applied:
// the metric counts it once, the rolled-back record holds the version back
// from both update paths, and the pending marker left for the boot guard is
// dropped because the failed version never booted.
func (a *autoUpdate) markMsiInstallFailed(version, logPath string) {
	agentstate.IncrementUpdateRejected("msi_install_unconfirmed")
	env := a.rollbackEnvFor("")
	record := RolledBackRecord{
		FailedVersion:   version,
		RestoredVersion: cliArgs.Version,
		RolledBackAt:    a.nowFn(),
		BootAttempts:    0,
		Outcome:         OutcomeInstallFailed,
	}
	if err := env.writeRolledBackRecord(record); err != nil {
		a.logger.Warn().Err(err).Msg("failed to write rolled-back record")
	}
	env.removePath(filepath.Join(env.stateDir, pendingFileName))
	a.lastMsiAttempt.Store(nil)
	a.logger.Error().
		Str("version", version).
		Str("msiexec_log", logPath).
		Msg("MSI install did not apply; this version is no longer retried until a newer release or a Fleet retry")
}

// canonicalVersion drops the "v" an operator may type ("update v0.6.3"):
// tags and the running version carry none, and a marker that differs from
// the running version only by it would be discarded as stale, leaving that
// update without a rollback.
func canonicalVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}
