package app

import (
	"errors"
	"fmt"
	"io"
	"os"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/license"
	"senhub-agent.go/internal/cliexit"
)

const (
	TierPro        = "pro"
	TierEnterprise = "enterprise"
)

// newGateValidator builds the licence validator used by the gate.
var newGateValidator = func() (*license.JWTValidator, error) {
	return license.GetDefaultValidator(7)
}

// exitFunc is the exit seam used when a command is refused.
var exitFunc = os.Exit

// tierRank maps a licence tier to a comparable rank.
func tierRank(t license.LicenseTier) int {
	switch t {
	case license.TierPro:
		return 1
	case license.TierEnterprise:
		return 2
	case license.TierFree:
		return 0
	default:
		return 0
	}
}

// gateDecision reports whether the licence in force satisfies the required tier.
// An empty requirement means no gate; an unknown requirement fails closed.
func gateDecision(required string, f license.InForce) bool {
	if required == "" {
		return true
	}
	var rank int
	switch required {
	case TierPro:
		rank = 1
	case TierEnterprise:
		rank = 2
	default:
		return false
	}
	return tierRank(f.Tier()) >= rank
}

// resolveForGate loads the configuration and evaluates the licence in force;
// it returns the evaluation, an optional cause and an optional warning.
// No raw error text is exposed and the token is never returned.
func resolveForGate(configPath string) (license.InForce, string, string) {
	data, err := configuration.LoadFromDisk(configPath, nil)
	if err != nil {
		cat := "invalid format"
		if errors.Is(err, os.ErrNotExist) {
			cat = "not found"
		} else if errors.Is(err, os.ErrPermission) {
			cat = "permission denied"
		}
		return license.InForce{State: license.StateNone}, "configuration unreadable (" + cat + "): " + configPath, ""
	}

	token := data.Agent.License
	if token == "" {
		return license.InForce{State: license.StateNone}, "", ""
	}

	v, err := newGateValidator()
	if err != nil {
		return license.InForce{State: license.StateInvalid}, "licence validator unavailable", ""
	}

	// Load the revocation list beside the configuration.
	var warning string
	var list *license.RevocationList
	raw, rerr := configuration.ReadRevocationsSidecar(configPath)
	if rerr != nil {
		warning = "revocation list unreadable"
	} else if raw != "" {
		l, lerr := v.ValidateRevocationList(raw)
		if lerr != nil {
			warning = "revocation list invalid"
		} else {
			list = l
		}
	}

	f := license.Evaluate(v, token, data.Agent.Key, list)

	// Refuse a machine-bound licence when no agent key is configured.
	if data.Agent.Key == "" && f.Parsed != nil && f.Parsed.Subject != "" && license.SubjectIsAgentKey(f.Parsed.Subject) {
		return license.InForce{State: license.StateInvalid}, "licence is bound to an agent key but no key is configured", warning
	}

	return f, "", warning
}

// resolveInForceForGate resolves the configuration path and evaluates the licence.
var resolveInForceForGate = func() (license.InForce, string, string) {
	path, _, err := resolveCLIConfigPath("")
	if err != nil {
		return license.InForce{State: license.StateNone}, "configuration path unresolved", ""
	}
	return resolveForGate(path)
}

// writeTierRefusal prints the refusal message for a gated command.
func writeTierRefusal(w io.Writer, name, required string) {
	fmt.Fprintf(w, "Error: the %q command requires a valid %s licence.\n", name, required)
	fmt.Fprintln(w, "No licence in force grants it; the command was not run.")
}

// enforceRequiredTier checks the licence tier required by a command.
func enforceRequiredTier(cmd ExtraCommand) bool {
	if cmd.RequiredTier == "" {
		return true
	}

	f, cause, warning := resolveInForceForGate()
	if warning != "" {
		fmt.Fprintln(os.Stderr, "Warning: "+warning)
	}

	if gateDecision(cmd.RequiredTier, f) {
		return true
	}

	writeTierRefusal(os.Stderr, cmd.Name, cmd.RequiredTier)
	if cause != "" {
		fmt.Fprintln(os.Stderr, "Cause: "+cause)
	}
	exitFunc(cliexit.Failure)
	return false
}

// dispatchExtraCommand runs a registered out-of-core command after its licence-tier check.
func dispatchExtraCommand(command string) bool {
	cmd, ok := extraCommands[command]
	if !ok {
		return false
	}
	if enforceRequiredTier(cmd) {
		cmd.Run()
	}
	return true
}
