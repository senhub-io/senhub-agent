//go:build linux

package app

import (
	"os"
	"os/exec"
)

// unitUpdateHooks returns the two update hooks, which share one unitRefresher
// that remembers the unit it replaced.
func unitUpdateHooks() (refresh func(newBinary string) (string, error), restore func() error) {
	r := &unitRefresher{
		unitPath: loadedUnitPath,
		read:     os.ReadFile,
		run: func(bin string) ([]byte, error) {
			return exec.Command(bin, "refresh-unit", "--yes").CombinedOutput() // #nosec G204 - the binary update just installed
		},
		reload: daemonReload,
		binaryExists: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && !info.IsDir()
		},
	}
	return r.refresh, r.restore
}
