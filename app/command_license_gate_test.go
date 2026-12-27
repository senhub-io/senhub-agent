package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/license"
)

func writeAgentConfig(t *testing.T, dir, key, licence string) string {
	t.Helper()
	path := filepath.Join(dir, "agent.yaml")
	content := "agent:\n  key: \"" + key + "\"\n  license: \"" + licence + "\"\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("failed to write agent config: %v", err)
	}
	return path
}

func withTestValidator(t *testing.T, ti *testIssuer) {
	t.Helper()
	old := newGateValidator
	newGateValidator = func() (*license.JWTValidator, error) { return ti.validator, nil }
	t.Cleanup(func() { newGateValidator = old })
}

func TestGateDecisionTable(t *testing.T) {
	ent := func(state license.State) license.InForce {
		return license.InForce{State: state, License: &license.License{Tier: license.TierEnterprise}}
	}
	pro := func(state license.State) license.InForce {
		return license.InForce{State: state, License: &license.License{Tier: license.TierPro}}
	}
	free := func(state license.State) license.InForce {
		return license.InForce{State: state, License: &license.License{Tier: license.TierFree}}
	}

	cases := []struct {
		name     string
		required string
		f        license.InForce
		want     bool
	}{
		{"empty required / valid enterprise", "", ent(license.StateValid), true},
		{"empty required / absent", "", license.InForce{State: license.StateNone}, true},

		{"enterprise / valid enterprise", TierEnterprise, ent(license.StateValid), true},
		{"enterprise / grace enterprise", TierEnterprise, ent(license.StateGrace), true},
		{"enterprise / valid pro", TierEnterprise, pro(license.StateValid), false},
		{"enterprise / valid free", TierEnterprise, free(license.StateValid), false},
		{"enterprise / expired", TierEnterprise, license.InForce{State: license.StateExpired}, false},
		{"enterprise / revoked", TierEnterprise, license.InForce{State: license.StateRevoked}, false},
		{"enterprise / invalid", TierEnterprise, license.InForce{State: license.StateInvalid}, false},
		{"enterprise / none", TierEnterprise, license.InForce{State: license.StateNone}, false},

		{"pro / valid enterprise", TierPro, ent(license.StateValid), true},
		{"pro / valid pro", TierPro, pro(license.StateValid), true},
		{"pro / grace enterprise", TierPro, ent(license.StateGrace), true},
		{"pro / valid free", TierPro, free(license.StateValid), false},
		{"pro / none", TierPro, license.InForce{State: license.StateNone}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gateDecision(tc.required, tc.f); got != tc.want {
				t.Errorf("gateDecision(%q) = %v, want %v", tc.required, got, tc.want)
			}
		})
	}

	for _, req := range []string{"free", "bogus", "ENTERPRISE", " enterprise"} {
		t.Run("unknown required "+req, func(t *testing.T) {
			if gateDecision(req, ent(license.StateValid)) {
				t.Errorf("gateDecision(%q) with valid enterprise = true, want false", req)
			}
		})
	}
}

func TestResolveForGateChain(t *testing.T) {
	ti := newTestIssuer(t)
	withTestValidator(t, ti)
	now := time.Now()

	t.Run("enterprise accepted", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "client1", "j1", now.Add(30*24*time.Hour)))
		f, cause, _ := resolveForGate(path)
		if f.Tier() != license.TierEnterprise {
			t.Fatalf("tier = %v, want enterprise (cause %q)", f.Tier(), cause)
		}
		if cause != "" {
			t.Errorf("cause = %q, want empty", cause)
		}
		if !gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = false, want true")
		}
	})
	t.Run("pro insufficient", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierPro, "client1", "jpro", now.Add(30*24*time.Hour)))
		f, cause, _ := resolveForGate(path)
		if f.Tier() != license.TierPro {
			t.Fatalf("tier = %v, want pro (cause %q)", f.Tier(), cause)
		}
		if cause != "" {
			t.Errorf("cause = %q, want empty", cause)
		}
		// A valid Pro licence is recognized but is not enough for an enterprise gate.
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) with pro licence = true, want false")
		}
	})

	t.Run("grace", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "client1", "j2", now.Add(-2*24*time.Hour)))
		f, _, _ := resolveForGate(path)
		if f.State != license.StateGrace {
			t.Errorf("state = %v, want grace", f.State)
		}
		if f.Tier() != license.TierEnterprise {
			t.Errorf("tier = %v, want enterprise", f.Tier())
		}
		if !gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = false, want true")
		}
	})

	t.Run("expired", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "client1", "j3", now.Add(-10*24*time.Hour)))
		f, _, _ := resolveForGate(path)
		if f.Tier() != license.TierFree {
			t.Errorf("tier = %v, want free", f.Tier())
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
	})

	t.Run("revoked", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "client1", "revme", now.Add(30*24*time.Hour)))
		sidecar := configuration.RevocationsSidecarPath(path)
		if err := os.WriteFile(sidecar, []byte(ti.revocationList(t, []string{"revme"}, 2)), 0o600); err != nil {
			t.Fatalf("failed to write revocation sidecar: %v", err)
		}
		f, _, _ := resolveForGate(path)
		if f.Tier() != license.TierFree {
			t.Errorf("tier = %v, want free", f.Tier())
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
	})

	t.Run("other machine", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "22222222-2222-2222-2222-222222222222",
			ti.licence(t, license.TierEnterprise, "11111111-1111-1111-1111-111111111111", "j5", now.Add(30*24*time.Hour)))
		f, _, _ := resolveForGate(path)
		if f.Tier() != license.TierFree {
			t.Errorf("tier = %v, want free", f.Tier())
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
	})

	t.Run("tampered token", func(t *testing.T) {
		dir := t.TempDir()
		tok := tamperToken(ti.licence(t, license.TierEnterprise, "client1", "j6", now.Add(30*24*time.Hour)))
		path := writeAgentConfig(t, dir, "", tok)
		f, _, _ := resolveForGate(path)
		if f.Tier() != license.TierFree {
			t.Errorf("tier = %v, want free", f.Tier())
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
	})

	t.Run("empty key bound to machine", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "33333333-3333-3333-3333-333333333333", "j7", now.Add(30*24*time.Hour)))
		f, cause, _ := resolveForGate(path)
		if f.Tier() != license.TierFree {
			t.Errorf("tier = %v, want free", f.Tier())
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
		if !strings.Contains(cause, "bound to an agent key") {
			t.Errorf("cause = %q, want it to contain %q", cause, "bound to an agent key")
		}
	})

	t.Run("revocation list unreadable", func(t *testing.T) {
		dir := t.TempDir()
		path := writeAgentConfig(t, dir, "", ti.licence(t, license.TierEnterprise, "client1", "j8", now.Add(30*24*time.Hour)))
		sidecar := configuration.RevocationsSidecarPath(path)
		if err := os.WriteFile(sidecar, []byte("pas-un-jwt"), 0o600); err != nil {
			t.Fatalf("failed to write revocation sidecar: %v", err)
		}
		f, _, warning := resolveForGate(path)
		if !gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = false, want true")
		}
		if !strings.Contains(warning, "revocation list") {
			t.Errorf("warning = %q, want it to contain %q", warning, "revocation list")
		}
	})

	t.Run("config unreadable", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "agent.yaml")
		// Malformed YAML whose unterminated value carries a fake secret: a
		// parser may quote the offending fragment, so the cause must not
		// echo the raw error (only the path and an error category).
		const fakeSecret = "SUPERSECRETLEAK"
		broken := "agent:\n  license: \"" + fakeSecret + "\n  key: \"x\n"
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatalf("failed to write broken config: %v", err)
		}
		f, cause, _ := resolveForGate(path)
		if !strings.Contains(cause, "configuration unreadable") {
			t.Errorf("cause = %q, want it to contain %q", cause, "configuration unreadable")
		}
		if strings.Contains(cause, fakeSecret) {
			t.Errorf("cause leaked a value fragment: %q", cause)
		}
		if gateDecision(TierEnterprise, f) {
			t.Errorf("gateDecision(enterprise) = true, want false")
		}
	})
}

func TestWriteTierRefusal(t *testing.T) {
	var buf bytes.Buffer
	writeTierRefusal(&buf, "somecmd", "enterprise")
	out := buf.String()
	for _, want := range []string{"somecmd", "enterprise", "requires", "the command was not run"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not contain %q: %q", want, out)
		}
	}
	if strings.Contains(out, "eyJ") {
		t.Errorf("output must not contain a JWT token: %q", out)
	}
	if strings.Contains(out, "token") {
		t.Errorf("output must not mention the token: %q", out)
	}
}
