//go:build windows

package auto_update

import (
	"time"

	"golang.org/x/sys/windows/svc/mgr"

	"senhub-agent.go/internal/agent/services/logger"
)

const (
	recoveryServiceName = "senhub-agent"
	recoveryResetPeriod = 86400
	recoveryRestartWait = 10 * time.Second
)

// recoveryNeedsRestore decides, purely, whether the service's restart policy
// matches what the MSI installs: three restart actions at 10 s and a reset
// period of a day.
func recoveryNeedsRestore(actions []mgr.RecoveryAction, resetSeconds uint32) bool {
	if resetSeconds != recoveryResetPeriod || len(actions) != 3 {
		return true
	}
	for _, action := range actions {
		if action.Type != mgr.ServiceRestart || action.Delay != recoveryRestartWait {
			return true
		}
	}
	return false
}

// EnsureServiceRecovery puts the service restart policy back when Windows
// Installer or an older MSI dropped it: without it a crash of any version is
// final instead of restarted every 10 s.
func EnsureServiceRecovery(log *logger.ModuleLogger) {
	m, err := mgr.Connect()
	if err != nil {
		log.Warn().Err(err).Msg("Cannot connect to the service manager; the restart policy was not checked")
		return
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(recoveryServiceName)
	if err != nil {
		log.Debug().Err(err).Msg("Service senhub-agent is not installed; the restart policy was not checked")
		return
	}
	defer func() { _ = s.Close() }()

	actions, err := s.RecoveryActions()
	if err != nil {
		log.Warn().Err(err).Msg("Cannot read the service restart policy")
		return
	}
	reset, err := s.ResetPeriod()
	if err != nil {
		log.Warn().Err(err).Msg("Cannot read the service restart reset period")
		return
	}
	if !recoveryNeedsRestore(actions, reset) {
		return
	}
	expected := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: recoveryRestartWait},
		{Type: mgr.ServiceRestart, Delay: recoveryRestartWait},
		{Type: mgr.ServiceRestart, Delay: recoveryRestartWait},
	}
	if err := s.SetRecoveryActions(expected, recoveryResetPeriod); err != nil {
		log.Warn().Err(err).
			Int("actions_found", len(actions)).
			Uint32("reset_period", reset).
			Msg("Service restart policy is missing or wrong and could not be restored")
		return
	}
	log.Info().
		Int("actions_found", len(actions)).
		Uint32("reset_period", reset).
		Msg("Service restart policy was missing; restored")
}
