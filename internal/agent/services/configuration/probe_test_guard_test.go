package configuration

import (
	"path/filepath"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func guardLocalProbe(enabled bool, params map[string]any) ProbeConfig {
	return ProbeConfig{
		Name:    "db",
		Type:    "postgres",
		Enabled: &enabled,
		Params:  params,
	}
}

func guardManagedProbe(local ProbeConfig, params map[string]any) extension.ManagedProbe {
	enabled := local.Enabled != nil && *local.Enabled
	return extension.ManagedProbe{
		Name:     local.Name,
		Type:     local.Type,
		Enabled:  enabled,
		Interval: 0,
		Params:   params,
	}
}

func TestProbeTestGuardFileSecret(t *testing.T) {
	configPath := writeSecurityTestConfig(t, `- name: db
  type: postgres
  params:
    host: db1
    password: ${secret:db.pw}
`)
	local := guardLocalProbe(true, map[string]any{
		"host":     "db1",
		"password": "resolved",
	})

	p := guardManagedProbe(local, map[string]any{"host": "db1"})
	if got := ProbeTestAdoptionRefusal(local, p, configPath, nil); got != RefusedInheritedSecret {
		t.Fatalf("missing password refusal = %q, want %q", got, RefusedInheritedSecret)
	}

	p.Params["password"] = "sealed"
	if got := ProbeTestAdoptionRefusal(local, p, configPath, nil); got != "" {
		t.Fatalf("supplied password refusal = %q, want none", got)
	}
}

func TestProbeTestGuardOverlaySecret(t *testing.T) {
	configPath := writeSecurityTestConfig(t, `- name: db
  type: postgres
  params: {}
`)
	local := guardLocalProbe(true, map[string]any{"token": "x"})
	specSecretKeys := []string{"token"}

	p := guardManagedProbe(local, map[string]any{})
	if got := ProbeTestAdoptionRefusal(local, p, configPath, specSecretKeys); got != RefusedInheritedSecret {
		t.Fatalf("missing token refusal = %q, want %q", got, RefusedInheritedSecret)
	}

	p.Params["token"] = "sealed"
	if got := ProbeTestAdoptionRefusal(local, p, configPath, specSecretKeys); got != "" {
		t.Fatalf("supplied token refusal = %q, want none", got)
	}
}

func TestProbeTestGuardUnknownSecretList(t *testing.T) {
	local := guardLocalProbe(true, map[string]any{"password": "resolved"})
	p := guardManagedProbe(local, map[string]any{})
	configPath := filepath.Join(t.TempDir(), "missing-agent.yaml")

	if got := ProbeTestAdoptionRefusal(local, p, configPath, nil); got != RefusedInheritedSecret {
		t.Fatalf("missing config refusal = %q, want %q", got, RefusedInheritedSecret)
	}
}

func TestProbeTestGuardAdoptionRefusalWins(t *testing.T) {
	configPath := writeSecurityTestConfig(t, `- name: db
  type: postgres
  params: {}
`)
	local := guardLocalProbe(false, map[string]any{})
	p := guardManagedProbe(local, map[string]any{})

	if got := ProbeTestAdoptionRefusal(local, p, configPath, nil); got != AdoptRefusedDisabled {
		t.Fatalf("disabled probe refusal = %q, want %q", got, AdoptRefusedDisabled)
	}
}

func TestMaskSubstitutedMasksTransientValue(t *testing.T) {
	const value = "transient-guard-value"
	release := MaskTransient(value)
	defer release()

	if got := MaskSubstituted("before " + value + " after"); strings.Contains(got, value) {
		t.Fatalf("MaskSubstituted() = %q, still contains transient value", got)
	}
}

func TestInstallLogMaskingIdempotent(t *testing.T) {
	InstallLogMasking()
	InstallLogMasking()
}
