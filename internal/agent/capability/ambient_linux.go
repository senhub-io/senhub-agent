//go:build linux

package capability

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/unix"
)

// ClearAmbient empties the ambient capability set on every thread. The
// unit grants CAP_NET_RAW through AmbientCapabilities= so that the agent
// itself can open raw ICMP sockets; a command it launches (the exec probe,
// a script) has no file capabilities and inherits capabilities only through
// the ambient set, so emptying it keeps CAP_NET_RAW away from children while
// the agent's permitted and effective sets keep it. Capabilities are per
// thread and a Go program runs several, hence AllThreadsSyscall, which works
// only in a binary built without cgo.
func ClearAmbient() error {
	_, _, errno := syscall.AllThreadsSyscall(
		unix.SYS_PRCTL,
		unix.PR_CAP_AMBIENT,
		uintptr(unix.PR_CAP_AMBIENT_CLEAR_ALL),
		0,
	)
	if errno != 0 {
		return fmt.Errorf("clearing the ambient capability set on every thread: %w", errno)
	}
	return nil
}
