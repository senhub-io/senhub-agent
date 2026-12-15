package auto_update

import (
	"context"
	"os"
	"runtime"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/instanceid"
	"senhub-agent.go/internal/agent/services/logger"
)

// ensureServiceRecovery is the seam over EnsureServiceRecovery so tests can
// observe the call from BeginBoot without touching the service manager.
var ensureServiceRecovery = EnsureServiceRecovery

// BootGuard is the start-of-process half of the update rollback: it counts
// this boot against a pending update and confirms the update once the agent
// has stayed up. All its methods are safe on a nil receiver.
type BootGuard struct {
	env    rollbackEnv
	action bootAction
	// confirmDelay overrides confirmAfter in tests; zero means confirmAfter.
	confirmDelay time.Duration
	// mu orders the delayed confirmation against a clean stop: whichever
	// runs first settles the marker and the other does nothing, so a clean
	// stop can never rewrite a marker the confirmation just removed.
	mu      sync.Mutex
	settled bool
}

func (a *autoUpdate) rollbackEnvFor(binary string) rollbackEnv {
	dir := a.stateDir
	if dir == "" {
		dir = instanceid.OwnStateDir()
	}
	return newRollbackEnv(dir, binary, a.logger)
}

func newRollbackEnv(stateDir, binary string, log *logger.ModuleLogger) rollbackEnv {
	var msiRollback func(version string) error
	if f := msiRollbackLauncher.Load(); f != nil {
		msiRollback = *f
	}
	return rollbackEnv{
		fs:          osRollbackFS{},
		stateDir:    stateDir,
		binary:      binary,
		version:     cliArgs.Version,
		canSwap:     selfApplyRefusalFor(runtime.GOOS, false) == "",
		now:         time.Now,
		log:         log,
		msi:         msiManaged(),
		msiRollback: msiRollback,
	}
}

// BeginBoot runs the rollback state machine for this process. When it returns
// a guard whose RolledBack is true the previous binary has been put back and
// the caller must exit non-zero so the service manager starts it.
func BeginBoot(base *logger.Logger) *BootGuard {
	log := logger.NewModuleLogger(base, "service.auto_update")
	exe, err := os.Executable()
	if err != nil {
		log.Warn().Err(err).Msg("Cannot locate the running executable; update rollback is inactive for this boot")
		return &BootGuard{}
	}
	env := newRollbackEnv(instanceid.OwnStateDir(), exe, log)
	g := &BootGuard{env: env, action: env.boot()}
	if !g.RolledBack() {
		ensureServiceRecovery(log)
	}
	return g
}

// RolledBack reports that this boot swapped the previous binary back.
func (g *BootGuard) RolledBack() bool {
	return g != nil && g.action == bootRolledBack
}

// ConfirmWhenHealthy marks the pending update as good once the agent has run
// for the confirmation delay; it returns at once and gives up if ctx ends
// first, so a process that dies early leaves the boot counted.
func (g *BootGuard) ConfirmWhenHealthy(ctx context.Context) {
	if g == nil || g.action != bootTracking {
		return
	}
	go func() {
		d := confirmAfter
		if g.confirmDelay > 0 {
			d = g.confirmDelay
		}
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.settled {
				return
			}
			if err := g.env.confirm(); err != nil {
				g.env.log.Warn().Err(err).Str("state_dir", g.env.stateDir).
					Msg("Could not confirm the update; it may be rolled back at a later restart")
				return
			}
			g.settled = true
			g.env.log.Info().Str("version", g.env.version).Msg("Update confirmed after a healthy run")
		}
	}()
}

// StoppedCleanly records that the service stopped on purpose before the
// update was confirmed, so this boot must not count against it.
func (g *BootGuard) StoppedCleanly() {
	if g == nil || g.action != bootTracking {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.settled {
		return
	}
	g.settled = true
	if err := g.env.cleanStop(); err != nil {
		g.env.log.Warn().Err(err).Str("state_dir", g.env.stateDir).
			Msg("Could not record clean stop; this start stays counted against the update")
		return
	}
	g.env.log.Info().Msg("Clean stop before the update was confirmed; this start is not counted against it")
}
