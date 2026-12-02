package configuration

import (
	"strings"
	"testing"
)

func TestGetConfigVersionHistory(t *testing.T) {
	history := GetConfigVersionHistory()
	if len(history) != CurrentConfigVersion {
		t.Fatalf("history has %d entries, want one per version 1..%d", len(history), CurrentConfigVersion)
	}
	for i, info := range history {
		if info.Version != i+1 {
			t.Errorf("entry %d has version %d, want %d (versions must be contiguous from 1)", i, info.Version, i+1)
		}
	}
	last := history[len(history)-1]
	if last.Version != CurrentConfigVersion {
		t.Errorf("last entry is version %d, want %d", last.Version, CurrentConfigVersion)
	}
	if last.MaxAgentVersion != "" {
		t.Errorf("last version has MaxAgentVersion %q, want empty (current version has no max)", last.MaxAgentVersion)
	}
	if first := history[0]; first.MigrationFromPrv {
		t.Errorf("first version has MigrationFromPrv true, want false (nothing migrates into version 1)")
	}
}

func TestValidateConfigVersion(t *testing.T) {
	if err := ValidateConfigVersion(0); err == nil {
		t.Error("ValidateConfigVersion(0) succeeded, want an error")
	}
	if err := ValidateConfigVersion(CurrentConfigVersion + 1); err == nil {
		t.Errorf("ValidateConfigVersion(%d) succeeded, want an error", CurrentConfigVersion+1)
	} else if !strings.Contains(err.Error(), "too new") {
		t.Errorf("error for a too-new version = %q, want it to mention \"too new\"", err.Error())
	}
	for v := 1; v <= CurrentConfigVersion; v++ {
		if err := ValidateConfigVersion(v); err != nil {
			t.Errorf("ValidateConfigVersion(%d) failed: %v", v, err)
		}
	}
}

func TestNeedsMigrationAndMigrationPath(t *testing.T) {
	if !NeedsMigration(1) {
		t.Error("NeedsMigration(1) = false, want true")
	}
	if !NeedsMigration(2) {
		t.Error("NeedsMigration(2) = false, want true")
	}
	if NeedsMigration(3) {
		t.Error("NeedsMigration(3) = true, want false")
	}
	if NeedsMigration(4) {
		t.Error("NeedsMigration(4) = true, want false")
	}

	if got := GetMigrationPath(1); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Errorf("GetMigrationPath(1) = %v, want [2 3]", got)
	}
	if got := GetMigrationPath(2); len(got) != 1 || got[0] != 3 {
		t.Errorf("GetMigrationPath(2) = %v, want [3]", got)
	}
	if got := GetMigrationPath(3); len(got) != 0 {
		t.Errorf("GetMigrationPath(3) = %v, want empty", got)
	}
	if got := GetMigrationPath(4); len(got) != 0 {
		t.Errorf("GetMigrationPath(4) = %v, want empty", got)
	}
}

func TestGetVersionDescription(t *testing.T) {
	history := GetConfigVersionHistory()
	known := history[CurrentConfigVersion-1]
	desc := GetVersionDescription(known.Version)
	if !strings.Contains(desc, known.Name) {
		t.Errorf("description for version %d = %q, want it to contain the version name %q", known.Version, desc, known.Name)
	}
	unknown := GetVersionDescription(CurrentConfigVersion + 10)
	if !strings.Contains(unknown, "Unknown") {
		t.Errorf("description for an unknown version = %q, want it to contain \"Unknown\"", unknown)
	}
}

func TestCheckCompatibility(t *testing.T) {
	// Version 1: compatible, needs migration with the full path and a warning.
	rep := CheckCompatibility(1)
	if !rep.Compatible {
		t.Error("CheckCompatibility(1).Compatible = false, want true")
	}
	if !rep.NeedsMigration {
		t.Error("CheckCompatibility(1).NeedsMigration = false, want true")
	}
	if got := rep.MigrationPath; len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Errorf("CheckCompatibility(1).MigrationPath = %v, want [2 3]", got)
	}
	if len(rep.Warnings) == 0 {
		t.Error("CheckCompatibility(1) produced no warning, want at least one")
	}
	if len(rep.Errors) != 0 {
		t.Errorf("CheckCompatibility(1) produced errors %v, want none", rep.Errors)
	}

	// Current version: compatible, no migration, no errors.
	rep = CheckCompatibility(3)
	if !rep.Compatible {
		t.Error("CheckCompatibility(3).Compatible = false, want true")
	}
	if rep.NeedsMigration {
		t.Error("CheckCompatibility(3).NeedsMigration = true, want false")
	}
	if len(rep.MigrationPath) != 0 {
		t.Errorf("CheckCompatibility(3).MigrationPath = %v, want empty", rep.MigrationPath)
	}
	if len(rep.Errors) != 0 {
		t.Errorf("CheckCompatibility(3) produced errors %v, want none", rep.Errors)
	}

	// Too-new version: incompatible with two errors, one asking for an agent update.
	rep = CheckCompatibility(4)
	if rep.Compatible {
		t.Error("CheckCompatibility(4).Compatible = true, want false")
	}
	if len(rep.Errors) != 2 {
		t.Fatalf("CheckCompatibility(4) produced %d errors (%v), want 2", len(rep.Errors), rep.Errors)
	}
	if !strings.Contains(rep.Errors[1], "update the agent") {
		t.Errorf("second error = %q, want it to contain \"update the agent\"", rep.Errors[1])
	}

	// Version below the minimum: incompatible.
	rep = CheckCompatibility(0)
	if rep.Compatible {
		t.Error("CheckCompatibility(0).Compatible = true, want false")
	}
}

func TestFormatCompatibilityReport(t *testing.T) {
	incompatible := FormatCompatibilityReport(CheckCompatibility(CurrentConfigVersion + 1))
	if !strings.Contains(incompatible, "INCOMPATIBLE") {
		t.Errorf("report for a too-new version = %q, want \"INCOMPATIBLE\"", incompatible)
	}

	migration := FormatCompatibilityReport(CheckCompatibility(1))
	if !strings.Contains(migration, "MIGRATION REQUIRED") {
		t.Errorf("report for version 1 = %q, want \"MIGRATION REQUIRED\"", migration)
	}
	if !strings.Contains(migration, "1 → 2 → 3") {
		t.Errorf("report for version 1 = %q, want the migration path \"1 → 2 → 3\"", migration)
	}

	compatible := FormatCompatibilityReport(CheckCompatibility(CurrentConfigVersion))
	if !strings.Contains(compatible, "COMPATIBLE") {
		t.Errorf("report for the current version = %q, want \"COMPATIBLE\"", compatible)
	}
	if strings.Contains(compatible, "INCOMPATIBLE") {
		t.Errorf("report for the current version = %q, must not mention \"INCOMPATIBLE\"", compatible)
	}
}

func TestGetCurrentVersionInfo(t *testing.T) {
	info := GetCurrentVersionInfo()
	if info.Version != CurrentConfigVersion {
		t.Errorf("GetCurrentVersionInfo().Version = %d, want %d", info.Version, CurrentConfigVersion)
	}
}
