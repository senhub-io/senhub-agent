// Package diagsource holds the in-process sources of the doctor and
// status reports, installed by the agent so an extension can obtain the
// exact CLI output without spawning a process.
package diagsource

import (
	"errors"
	"sync"
)

// ErrNotInstalled is returned when the agent did not register a source.
var ErrNotInstalled = errors.New("the agent did not register this source")

type sources struct {
	doctor func() ([]byte, error)
	status func() ([]byte, error)
}

var (
	mu     sync.Mutex
	shared sources
)

// Install registers the doctor and status sources, replacing any
// previously installed ones.
func Install(doctor, status func() ([]byte, error)) {
	mu.Lock()
	defer mu.Unlock()
	shared = sources{doctor: doctor, status: status}
}

// Doctor returns the JSON of `senhub-agent doctor --json`.
func Doctor() ([]byte, error) {
	mu.Lock()
	fn := shared.doctor
	mu.Unlock()
	if fn == nil {
		return nil, ErrNotInstalled
	}
	return fn()
}

// Status returns the JSON of `senhub-agent status --json`.
func Status() ([]byte, error) {
	mu.Lock()
	fn := shared.status
	mu.Unlock()
	if fn == nil {
		return nil, ErrNotInstalled
	}
	return fn()
}
