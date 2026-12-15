//go:build windows

package auto_update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"senhub-agent.go/internal/agent/cliArgs"
)

const serviceName = "senhub-agent"

// serviceSelfStoppable reports whether the current process is the running
// instance of the service, in which case a clean SCM stop can be requested
// instead of a bare os.Exit that the SCM records as a crash.
func serviceSelfStoppable() bool {
	m, err := mgr.Connect()
	if err != nil {
		return false
	}
	defer m.Disconnect() //nolint:errcheck // best-effort release
	s, err := m.OpenService(serviceName)
	if err != nil {
		return false
	}
	defer s.Close() //nolint:errcheck // best-effort release
	st, err := s.Query()
	if err != nil {
		return false
	}
	return st.State == svc.Running && st.ProcessId == uint32(os.Getpid())
}

// requestServiceStop asks the SCM for a clean stop of the agent service. The
// status Control returns may still read Running: the request is queued to the
// service's own handler, so success here only means the SCM accepted it.
func requestServiceStop() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connecting to the service manager: %w", err)
	}
	defer m.Disconnect() //nolint:errcheck // best-effort release
	s, err := m.OpenService(serviceName)
	if err != nil {
		return fmt.Errorf("opening service %s: %w", serviceName, err)
	}
	defer s.Close() //nolint:errcheck // best-effort release
	if _, err := s.Control(svc.Stop); err != nil {
		return fmt.Errorf("sending stop to %s: %w", serviceName, err)
	}
	return nil
}

// startFailedStartWatcher spawns a detached copy of the previous binary that
// watches whether the service ever comes up on the new one. The watcher must
// outlive the service process because the service exits right after launching
// it. It reports whether the watcher was actually started.
func (a *autoUpdate) startFailedStartWatcher(toVersion string, startIfStopped bool) bool {
	warn := func(err error) {
		a.logger.Warn().
			Err(err).
			Msg("Could not start the update watcher; a build that fails to start will not be rolled back")
	}
	if toVersion == "" {
		warn(errors.New("no resolved target version"))
		return false
	}
	target, err := a.targetBinaryPath()
	if err != nil {
		warn(err)
		return false
	}
	env := a.rollbackEnvFor(target)
	previous := env.previousPath()
	if _, err := os.Stat(previous); err != nil {
		warn(err)
		return false
	}
	watchExe := filepath.Join(env.stateDir, "update-watch.exe")
	if err := copyFile(previous, watchExe); err != nil {
		warn(err)
		return false
	}
	args := []string{
		"update-watch",
		"--binary", target,
		"--version", toVersion,
		"--from", cliArgs.Version,
		"--state-dir", env.stateDir,
	}
	if startIfStopped {
		args = append(args, "--start-if-stopped")
	}
	cmd := exec.Command(watchExe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		warn(err)
		return false
	}
	if err := cmd.Process.Release(); err != nil {
		a.logger.Debug().Err(err).Msg("Releasing the update watcher handle failed")
	}
	return true
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // read-only handle
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
