package entity

import (
	"os"
	"path/filepath"
	"testing"
)

// resetIdentityMigrationsForTest restores the undecided state between cases.
func resetIdentityMigrationsForTest() {
	identityMigrations.Store(0)
}

func readMigrationFile(t *testing.T, dir string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, identityMigrationFile))
	if err != nil {
		t.Fatalf("reading the decision file: %v", err)
	}
	return string(content)
}

func TestDecideIdentityMigrations(t *testing.T) {
	tests := []struct {
		name          string
		priorContent  string
		hasFile       bool
		hadPriorState bool
		wantAllowed   bool
		wantFile      string
		wantFileNew   bool
	}{
		{
			name:          "no file, prior state",
			hadPriorState: true,
			wantAllowed:   true,
			wantFile:      "migrate\n",
			wantFileNew:   true,
		},
		{
			name:        "no file, fresh install",
			wantAllowed: false,
			wantFile:    "fresh\n",
			wantFileNew: true,
		},
		{
			name:          "fresh decision survives a restart",
			hasFile:       true,
			priorContent:  "fresh\n",
			hadPriorState: true,
			wantAllowed:   false,
			wantFile:      "fresh\n",
		},
		{
			name:         "migrate decision stands without prior state",
			hasFile:      true,
			priorContent: "migrate\n",
			wantAllowed:  true,
			wantFile:     "migrate\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(resetIdentityMigrationsForTest)
			resetIdentityMigrationsForTest()
			dir := t.TempDir()
			if tt.hasFile {
				if err := os.WriteFile(filepath.Join(dir, identityMigrationFile), []byte(tt.priorContent), 0o644); err != nil {
					t.Fatalf("writing the decision file: %v", err)
				}
			}
			allowed, err := DecideIdentityMigrations(dir, tt.hadPriorState)
			if err != nil {
				t.Fatalf("DecideIdentityMigrations: %v", err)
			}
			if allowed != tt.wantAllowed {
				t.Fatalf("allowed = %v, want %v", allowed, tt.wantAllowed)
			}
			if got := readMigrationFile(t, dir); got != tt.wantFile {
				t.Fatalf("decision file = %q, want %q", got, tt.wantFile)
			}
			if IdentityMigrationsAllowed() != tt.wantAllowed {
				t.Fatalf("IdentityMigrationsAllowed() = %v, want %v", IdentityMigrationsAllowed(), tt.wantAllowed)
			}
		})
	}
}

func TestDecideIdentityMigrationsEmptyDir(t *testing.T) {
	t.Cleanup(resetIdentityMigrationsForTest)
	resetIdentityMigrationsForTest()
	allowed, err := DecideIdentityMigrations("", false)
	if err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	if !allowed {
		t.Fatalf("allowed = false, want true")
	}
	if !IdentityMigrationsAllowed() {
		t.Fatalf("IdentityMigrationsAllowed() = false after an empty dir, want true")
	}
}
