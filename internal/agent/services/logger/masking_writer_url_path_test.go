package logger

import (
	"strings"
	"testing"
)

func TestTheJournalMasksACredentialPairInAURLPath(t *testing.T) {
	line := `2026-12-04 21:40:12.004 WRN Target check failed error="Get \"http://127.0.0.1:9/x%20key:%20hunter\": dial tcp 127.0.0.1:9: connect: connection refused" probe=http_check target="http://127.0.0.1:9/token: hunter"`
	got := redactText(line)
	if strings.Contains(got, "hunter") {
		t.Errorf("journal line keeps the secret in clear:\n%s", got)
	}
	for _, want := range []string{`/x%20key:%20***\"`, `target="http://127.0.0.1:9/token: ***"`, "probe=http_check", "connection refused"} {
		if !strings.Contains(got, want) {
			t.Errorf("journal line lost %q:\n%s", want, got)
		}
	}
}
