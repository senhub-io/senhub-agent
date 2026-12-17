package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// maxPIDAdoptions bounds how many times run() accepts a new PID on the
// same binary during settle; beyond that something keeps restarting the
// service and the update is considered failed.
const maxPIDAdoptions = 3

// serviceRestarter holds what restarting the installed service needs, so
// the sequence can be tested without systemd.
type serviceRestarter struct {
	installed  func() bool
	isActive   func() bool
	mainPID    func() string
	restart    func() error
	exePath    func(pid string) (string, error)
	version    func(exe string) string
	wait       time.Duration
	poll       time.Duration
	settle     time.Duration
	statusHint string
	// startIfStopped starts a service that is installed but not running
	// instead of leaving it alone.
	startIfStopped bool
	// resetFailed clears the unit's failed state before a restart: a
	// restart is refused while the start limit is tripped, which a
	// crashing binary causes.
	resetFailed func() error
}

// run restarts the service when it is installed and running, waits for a
// new process, and checks that the process executes a binary still on
// disk, i.e. the one just installed. "" means there was no running
// service to restart.
func (r serviceRestarter) run() (string, error) {
	if !r.installed() || (!r.isActive() && !r.startIfStopped) {
		return "", nil
	}
	before := r.mainPID()
	var resetErr error
	if r.resetFailed != nil {
		if err := r.resetFailed(); err != nil {
			resetErr = fmt.Errorf("clearing the failed state of the service: %w", err)
		}
	}
	if err := r.restart(); err != nil {
		return "", errors.Join(fmt.Errorf("restarting the service: %w", err), resetErr)
	}
	deadline := time.Now().Add(r.wait)
	pid := ""
	for {
		pid = r.mainPID()
		if r.isActive() && pid != "" && pid != "0" && pid != before {
			break
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("the service did not come back within %s; %s", r.wait, r.statusHint)
		}
		time.Sleep(r.poll)
	}
	exe, err := r.exePath(pid)
	if err != nil {
		return "", fmt.Errorf("reading the running binary of process %s: %w", pid, err)
	}
	if strings.HasSuffix(exe, " (deleted)") {
		return "", fmt.Errorf("the service restarted but runs a binary that no longer exists (%s)", exe)
	}
	if r.settle > 0 {
		settleDeadline := time.Now().Add(r.settle)
		adoptions := 0
		for {
			cur := r.mainPID()
			stable := r.isActive() && cur == pid
			if !stable && r.isActive() && cur != "" && cur != "0" {
				// A process that is gone before its binary can be read is a
				// restart still in progress: probe again on the next poll.
				if newExe, err := r.exePath(cur); err == nil {
					if newExe != exe {
						return "", fmt.Errorf("the service was restarted during settle but now runs %s instead of %s", newExe, exe)
					}
					if adoptions >= maxPIDAdoptions {
						return "", fmt.Errorf("the service was restarted %d times within %s of its start; %s", adoptions+1, r.settle, r.statusHint)
					}
					adoptions++
					pid = cur
					settleDeadline = time.Now().Add(r.settle)
					stable = true
				}
			}
			if time.Now().After(settleDeadline) {
				if stable {
					break
				}
				return "", fmt.Errorf("the service stopped within %s of its start; %s", r.settle, r.statusHint)
			}
			time.Sleep(r.poll)
		}
	}
	line := "Service restarted"
	if resetErr != nil {
		line += " (" + resetErr.Error() + ")"
	}
	if v := strings.TrimSpace(r.version(exe)); v != "" {
		line += "; it now runs " + v
	}
	return line + ".", nil
}
