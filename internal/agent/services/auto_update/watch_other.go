//go:build !windows

package auto_update

import "errors"

// startFailedStartWatcher is a no-op off Windows: the self-exit restart path
// only exists for the Windows service.
func (a *autoUpdate) startFailedStartWatcher(toVersion string, startIfStopped bool) bool {
	return false
}

func serviceSelfStoppable() bool { return false }

func requestServiceStop() error {
	return errors.New("stopping the service is not supported on this platform")
}
