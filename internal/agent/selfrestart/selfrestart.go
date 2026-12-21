// Package selfrestart lets an extension ask for the agent process to be
// restarted, and accepts only when a service manager would start it again.
package selfrestart

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ExitCode is the exit code of a requested restart. Any non-zero code
// would do: systemd restarts every exit, and the Windows service recovery
// restarts a process that ends without reporting a stop.
const ExitCode = 75

const defaultDelay = time.Second

type restarter struct {
	supervised func() error
	restart    func(reason string)
	pending    bool
	delay      time.Duration
}

var (
	mu     sync.Mutex
	shared = restarter{delay: defaultDelay}
)

// Install sets how a request is judged and carried out: supervised says
// why no service manager would start the agent again (nil error: one
// would), restart stops the agent and exits.
func Install(supervised func() error, restart func(reason string)) {
	mu.Lock()
	defer mu.Unlock()
	shared = restarter{supervised: supervised, restart: restart, delay: defaultDelay}
}

// Request accepts a restart or says why not. On acceptance it returns at
// once and restarts after a short delay, so the caller can log and answer
// first. Only one restart can be under way.
func Request(reason string) error {
	mu.Lock()
	defer mu.Unlock()
	if shared.supervised == nil || shared.restart == nil {
		return errors.New("no service manager would restart the agent")
	}
	if err := shared.supervised(); err != nil {
		return fmt.Errorf("no service manager would restart the agent: %w", err)
	}
	if shared.pending {
		return errors.New("a restart is already under way")
	}
	shared.pending = true
	restart, delay := shared.restart, shared.delay
	time.AfterFunc(delay, func() { restart(reason) })
	return nil
}
