package logredact

import (
	"strings"
	"testing"
)

// Canary values used only here, on disk; never sent to any model.
const (
	canaryPassword = "S3cr3tCanaryPw99zz"
	canaryToken    = "Abc123Def456Ghi789Jkl"
)

// TestRedactMasksConnectionString pins the one key added to the secret list.
func TestRedactMasksConnectionString(t *testing.T) {
	in := "dsn connection_string=" + canaryPassword + " end"
	out := String(in)
	if strings.Contains(out, canaryPassword) {
		t.Errorf("connection_string value leaked: %q", out)
	}
}

// TestRedactWithReplacement checks the configurable replacement token: the same
// rules, a different label, so a caller (the inventory command) can show
// <redacted> while logs keep ***.
func TestRedactWithReplacement(t *testing.T) {
	in := "password=" + canaryPassword
	out := RedactWith(in, Options{Replacement: "<redacted>"}, nil)
	if strings.Contains(out, canaryPassword) {
		t.Errorf("secret leaked: %q", out)
	}
	if !strings.Contains(out, "<redacted>") {
		t.Errorf("custom replacement not used: %q", out)
	}
	// Default keeps the historical token.
	if got := String(in); !strings.Contains(got, "***") || strings.Contains(got, "<redacted>") {
		t.Errorf("default replacement changed: %q", got)
	}
}

// TestCredentialCanariesNeverLeak plants canaries in the forms the shared rules
// cover (a key=value pair, a DSN userinfo, an Authorization header) and checks
// the value never survives.
func TestCredentialCanariesNeverLeak(t *testing.T) {
	carriers := []string{
		"level=info password=" + canaryPassword + " token=" + canaryToken,
		"dsn postgres://user:" + canaryPassword + "@db01:5432/app",
		"Authorization: Bearer " + canaryToken,
	}
	for i, in := range carriers {
		out := String(in)
		for _, secret := range []string{canaryPassword, canaryToken} {
			if strings.Contains(out, secret) {
				t.Errorf("carrier %d: secret %q leaked: %q", i, secret, out)
			}
		}
	}
}

// BenchmarkRedactOrdinaryLogLine measures Redact on a typical log line.
func BenchmarkRedactOrdinaryLogLine(b *testing.B) {
	line := `2026-12-26 10:00:00 INF probe=postgresql host=db01 port=5432 rows=128 latency_ms=4 msg="collection ok"`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Redact(line, nil)
	}
}
