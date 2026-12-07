//go:build !windows

package auto_update

import "senhub-agent.go/internal/agent/services/logger"

// EnsureServiceRecovery is a no-op off Windows: the service restart policy is
// a Windows service manager concept.
func EnsureServiceRecovery(*logger.ModuleLogger) {}
