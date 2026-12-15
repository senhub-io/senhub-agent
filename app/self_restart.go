package app

import (
	"errors"
	"os"
	"runtime"

	"senhub-agent.go/internal/agent/selfrestart"
	"senhub-agent.go/internal/agent/services/logger"
)

// supervisedLinux accepts a restart only under systemd, which sets
// INVOCATION_ID for every service it starts; the unit restarts any exit.
func supervisedLinux() error {
	if runtime.GOOS != "linux" {
		return errors.New("the agent does not run under systemd")
	}
	if os.Getenv("INVOCATION_ID") == "" {
		return errors.New("the agent runs outside systemd: nothing would start it again")
	}
	return nil
}

// supervisedWindowsService accepts a restart when the service carries the
// recovery action that starts it again after an exit.
func supervisedWindowsService(recoveryOK bool) func() error {
	return func() error {
		if !recoveryOK {
			return errors.New("the service has no restart recovery action")
		}
		return nil
	}
}

// restartAgentProcess stops the agent as a service stop would, then exits
// with the restart code. It does not release prg.done: the main flow
// would otherwise return first and end the process with code 0. A stop
// already under way wins: the operator asked for the agent to stay down.
func restartAgentProcess(prg *program, log *logger.Logger) func(string) {
	return func(reason string) {
		log.Warn().Str("reason", reason).Msg("Restarting at the request of an extension")
		if !prg.shutdown() {
			log.Info().Msg("Restart dropped: the agent is already stopping")
			return
		}
		os.Exit(selfrestart.ExitCode)
	}
}
