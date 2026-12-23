package app

import (
	"bytes"
	"fmt"
	"os"
	"strings"
)

// unitRefresher is what refreshing the unit after update needs from the
// host, so the decision can be tested without systemd.
type unitRefresher struct {
	unitPath func() string
	read     func(path string) ([]byte, error)
	// run runs refresh-unit --yes from the new binary, so the unit comes
	// from the template of the version just installed, not the one that
	// downloaded it.
	run          func(newBinary string) ([]byte, error)
	reload       func() error
	binaryExists func(string) bool

	path     string
	previous []byte
}

// refresh brings a CLI-installed unit up to date with the new binary. A
// host with no unit, or whose unit belongs to the .deb/.rpm package, has
// nothing to do here. It returns a line to print when the unit changed.
func (r *unitRefresher) refresh(newBinary string) (string, error) {
	path := r.unitPath()
	before, err := r.read(path)
	if err != nil || unitOwnedByPackage(path) {
		return "", nil
	}
	r.path = path
	r.previous = before
	if out, err := r.run(newBinary); err != nil {
		return "", fmt.Errorf("%s refresh-unit: %w: %s", newBinary, err, bytes.TrimSpace(out))
	}
	after, err := r.read(path)
	if err != nil {
		return "", fmt.Errorf("reading %s after refresh-unit: %w", path, err)
	}
	if bytes.Equal(before, after) {
		return "", nil
	}
	message := fmt.Sprintf("Systemd unit refreshed from the new binary: %s", path)
	if notice := syscallFilterNotice(string(after)); notice != "" {
		// update does not show refresh-unit's output, so include the notice here.
		message += "\n" + notice
	}
	return message, nil
}

// restore puts back the unit read before the refresh, for the previous
// binary may not run under the refreshed one. It compares with the file on
// disk because a refresh can fail after it wrote the unit.
func (r *unitRefresher) restore() error {
	if r.previous == nil {
		return nil
	}
	target := restorableUnit(string(r.previous), r.binaryExists)
	current, err := r.read(r.path)
	if err == nil && bytes.Equal(current, []byte(target)) {
		return nil
	}
	if err := writeRefreshedUnit(r.path, target, r.reload); err != nil {
		return fmt.Errorf("restoring the previous unit %s: %w", r.path, err)
	}
	return nil
}

// restorableUnit returns the previous unit unchanged unless it uses the legacy
// managed binary and that binary is gone. refresh-unit moves that binary to
// the system path and removes the old copy, so only then does ExecStart
// follow it and WorkingDirectory, which may be gone too, get dropped.
func restorableUnit(previous string, binaryExists func(string) bool) string {
	execStart, _ := installedExecStart(previous)
	if execStart == "" {
		return previous
	}
	binPath, args := splitExecStartLine(execStart)
	unescapedBinPath := unescapeSystemdPath(binPath)
	if unescapedBinPath != legacyManagedBinaryPath() || binaryExists(unescapedBinPath) {
		return previous
	}

	replacement := packagedExecStartLine()
	if args != "" {
		replacement = "ExecStart=" + systemBinaryUnitPath() + " " + args
	}
	lines := strings.Split(previous, "\n")
	kept := make([]string, 0, len(lines))
	replaced := false
	for _, line := range lines {
		if strings.HasPrefix(line, "WorkingDirectory=") {
			continue
		}
		if !replaced && strings.HasPrefix(line, "ExecStart=") {
			line = replacement
			replaced = true
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// writeRefreshedUnit replaces the unit file and reloads systemd. It writes
// that one file: drop-ins under <unit>.d/ are the operator's and stay as
// they are, so systemd applies them to the refreshed unit after the reload.
func writeRefreshedUnit(unitPath, refreshed string, reload func() error) error {
	if err := os.WriteFile(unitPath, []byte(refreshed), 0o644); err != nil { // #nosec G306 - systemd units are world-readable
		return fmt.Errorf("writing unit file: %w", err)
	}
	return reload()
}
