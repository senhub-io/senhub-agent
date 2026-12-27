package app

import (
	"testing"

	"senhub-agent.go/internal/agent/services/license"
	"senhub-agent.go/internal/cliexit"
)

// TestDispatchExtraCommandDoesNotRunWhenRefused proves that dispatchExtraCommand
// only calls Run when enforceRequiredTier returns true. The exitFunc stub
// RETURNS (no panic): the program must not rely on os.Exit actually halting
// execution for the gate to be safe.
func TestDispatchExtraCommandDoesNotRunWhenRefused(t *testing.T) {
	ran := false
	name := "zzgatewiringtest"

	RegisterCommand(ExtraCommand{
		Name:         name,
		RequiredTier: TierEnterprise,
		Run:          func() { ran = true },
	})
	t.Cleanup(func() { delete(extraCommands, name) })

	// Save and restore the gate hooks.
	origResolve := resolveInForceForGate
	origExit := exitFunc
	t.Cleanup(func() {
		resolveInForceForGate = origResolve
		exitFunc = origExit
	})

	// Free license: enterprise tier is refused.
	resolveInForceForGate = func() (license.InForce, string, string) {
		return license.InForce{State: license.StateNone}, "", ""
	}

	exitCalled := false
	exitCode := 0
	exitFunc = func(code int) {
		// Returns deliberately: the gate must not depend on os.Exit to stop execution.
		exitCalled = true
		exitCode = code
	}

	handled := dispatchExtraCommand(name)

	if !handled {
		t.Error("handled = false, want true: registered command must be handled")
	}
	if !exitCalled {
		t.Error("gate not enforced: exitFunc was not called")
	}
	if exitCode != cliexit.Failure {
		t.Errorf("exitCode = %d, want %d", exitCode, cliexit.Failure)
	}
	if ran {
		t.Error("Run was called despite refusal: gate not enforced before Run")
	}
}

// TestDispatchExtraCommandUnknownReturnsFalse verifies that an unregistered
// command is reported as not handled.
func TestDispatchExtraCommandUnknownReturnsFalse(t *testing.T) {
	if dispatchExtraCommand("zz-not-registered-xyz") {
		t.Error("dispatchExtraCommand returned true for an unknown command, want false")
	}
}

// TestEnforceRequiredTierEmptyAllows verifies that a command with no required
// tier is always allowed (existing verbs unchanged).
func TestEnforceRequiredTierEmptyAllows(t *testing.T) {
	if !enforceRequiredTier(ExtraCommand{Name: "x", RequiredTier: ""}) {
		t.Error("enforceRequiredTier returned false for empty RequiredTier, want true")
	}
}
