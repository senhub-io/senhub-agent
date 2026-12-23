//go:build linux

package app

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
)

func readSystemdVersion() (int, error) {
	out, err := exec.Command("systemctl", "--version").Output()
	if err != nil {
		return 0, fmt.Errorf("systemctl --version: %w", err)
	}
	version, err := parseSystemdVersion(string(out))
	if err != nil {
		return 0, fmt.Errorf("systemctl --version: %w", err)
	}
	return version, nil
}

// Several steps of one command need the version; cache the probe so a read
// failure produces only one warning.
var hostSystemdVersion = sync.OnceValue(func() int {
	version, err := readSystemdVersion()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: the systemd version could not be read (%v); the unit is written with its system call filter.\n", err)
		return 0
	}
	return version
})

func printSyscallFilterNotice() {
	// A package-owned unit is never rewritten, so only the unit on disk can
	// say whether its filter was omitted.
	data, err := os.ReadFile(loadedUnitPath())
	if err != nil {
		return
	}
	if notice := syscallFilterNotice(string(data)); notice != "" {
		fmt.Println(notice)
	}
}
