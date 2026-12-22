package aixstat

import (
	"reflect"
	"testing"
	"time"
)

func TestParseErrpt_RecordedEntries(t *testing.T) {
	loc := time.FixedZone("CET", 3600)
	entries := ParseErrpt(readFixture(t, "errpt_a.txt"), loc)
	if len(entries) != 2 {
		t.Fatalf("ParseErrpt returned %d entries, want 2: %+v", len(entries), entries)
	}

	t.Run("disk error", func(t *testing.T) {
		got := entries[0]
		if got.Label != "SC_DISK_ERR2" {
			t.Errorf("Label = %q, want %q", got.Label, "SC_DISK_ERR2")
		}
		if got.Identifier != "B6267342" {
			t.Errorf("Identifier = %q, want %q", got.Identifier, "B6267342")
		}
		if got.Sequence != 1874 {
			t.Errorf("Sequence = %d, want 1874", got.Sequence)
		}
		if got.MachineID != "00C8A1B24C00" {
			t.Errorf("MachineID = %q, want %q", got.MachineID, "00C8A1B24C00")
		}
		if got.NodeID != "lpar-test-01" {
			t.Errorf("NodeID = %q, want %q", got.NodeID, "lpar-test-01")
		}
		if got.Class != "H" {
			t.Errorf("Class = %q, want H", got.Class)
		}
		if got.Type != "PERM" {
			t.Errorf("Type = %q, want PERM", got.Type)
		}
		if got.WPAR != "Global" {
			t.Errorf("WPAR = %q, want Global", got.WPAR)
		}
		if got.ResourceName != "hdisk3" {
			t.Errorf("ResourceName = %q, want hdisk3", got.ResourceName)
		}
		if got.ResourceClass != "disk" {
			t.Errorf("ResourceClass = %q, want disk", got.ResourceClass)
		}
		if got.ResourceType != "mpioosdisk" {
			t.Errorf("ResourceType = %q, want mpioosdisk", got.ResourceType)
		}
		if got.Location != "U8284.22A.0000000-V7-C12-T1-L1000000000000" {
			t.Errorf("Location = %q, want U8284.22A.0000000-V7-C12-T1-L1000000000000", got.Location)
		}
		if got.RawTime != "Tue Dec 22 09:41:07 CET 2026" {
			t.Errorf("RawTime = %q, want %q", got.RawTime, "Tue Dec 22 09:41:07 CET 2026")
		}
		wantTime := time.Date(2026, time.December, 22, 9, 41, 7, 0, loc)
		if !got.Time.Equal(wantTime) || got.Time.Location() != loc {
			t.Errorf("Time = %v, want %v in the supplied location", got.Time, wantTime)
		}
		if got.Description != "DISK OPERATION ERROR" {
			t.Errorf("Description = %q, want %q", got.Description, "DISK OPERATION ERROR")
		}
		wantProbableCauses := []string{"DASD DEVICE", "STORAGE DEVICE CABLE"}
		if !reflect.DeepEqual(got.ProbableCauses, wantProbableCauses) {
			t.Errorf("ProbableCauses = %q, want %q", got.ProbableCauses, wantProbableCauses)
		}
		wantFailureCauses := []string{"DISK DRIVE", "DISK DRIVE ELECTRONICS"}
		if !reflect.DeepEqual(got.FailureCauses, wantFailureCauses) {
			t.Errorf("FailureCauses = %q, want %q", got.FailureCauses, wantFailureCauses)
		}
		wantActions := []string{"PERFORM PROBLEM DETERMINATION PROCEDURES"}
		if !reflect.DeepEqual(got.RecommendedActions, wantActions) {
			t.Errorf("RecommendedActions = %q, want %q", got.RecommendedActions, wantActions)
		}
	})

	t.Run("error logging enabled", func(t *testing.T) {
		got := entries[1]
		if got.Label != "ERRLOG_ON" {
			t.Errorf("Label = %q, want %q", got.Label, "ERRLOG_ON")
		}
		if got.Identifier != "9DBCFDEE" {
			t.Errorf("Identifier = %q, want %q", got.Identifier, "9DBCFDEE")
		}
		if got.Sequence != 1873 {
			t.Errorf("Sequence = %d, want 1873", got.Sequence)
		}
		if got.Class != "O" {
			t.Errorf("Class = %q, want O", got.Class)
		}
		if got.Type != "TEMP" {
			t.Errorf("Type = %q, want TEMP", got.Type)
		}
		if got.ResourceName != "errdemon" {
			t.Errorf("ResourceName = %q, want errdemon", got.ResourceName)
		}
		if got.RawTime != "Mon Dec 7 08:14:22 CET 2026" {
			t.Errorf("RawTime = %q, want normalized value %q", got.RawTime, "Mon Dec 7 08:14:22 CET 2026")
		}
		wantTime := time.Date(2026, time.December, 7, 8, 14, 22, 0, loc)
		if !got.Time.Equal(wantTime) || got.Time.Location() != loc {
			t.Errorf("Time = %v, want %v in the supplied location", got.Time, wantTime)
		}
		if got.Description != "ERROR LOGGING TURNED ON" {
			t.Errorf("Description = %q, want %q", got.Description, "ERROR LOGGING TURNED ON")
		}
		wantProbableCauses := []string{"ERRDEMON STARTED AUTOMATICALLY"}
		if !reflect.DeepEqual(got.ProbableCauses, wantProbableCauses) {
			t.Errorf("ProbableCauses = %q, want %q", got.ProbableCauses, wantProbableCauses)
		}
		wantUserCauses := []string{"/USR/LIB/ERRDEMON COMMAND"}
		if !reflect.DeepEqual(got.UserCauses, wantUserCauses) {
			t.Errorf("UserCauses = %q, want %q", got.UserCauses, wantUserCauses)
		}
		wantActions := []string{"NONE"}
		if !reflect.DeepEqual(got.RecommendedActions, wantActions) {
			t.Errorf("RecommendedActions = %q, want %q", got.RecommendedActions, wantActions)
		}
	})
}

func TestParseErrpt_EmptyInput(t *testing.T) {
	if entries := ParseErrpt(nil, time.UTC); len(entries) != 0 {
		t.Fatalf("ParseErrpt returned %d entries for empty input, want none: %+v", len(entries), entries)
	}
}

func TestErrptStartArg_FormatsLocalTime(t *testing.T) {
	loc := time.FixedZone("CET", 3600)
	stamp := time.Date(2026, time.December, 22, 9, 41, 7, 0, loc)
	if got, want := ErrptStartArg(stamp, loc), "1222094126"; got != want {
		t.Fatalf("ErrptStartArg() = %q, want %q", got, want)
	}
}

func TestParseErrpt_EntriesWithoutSeparatorAfterDetailData(t *testing.T) {
	out := "LABEL:\t\tFIRST\nIDENTIFIER:\t11111111\nSequence Number: 10\nClass: H\nType: PERM\n\n" +
		"Detail Data\nSENSE DATA\nType: not a header\n" +
		"LABEL:\t\tSECOND\nIDENTIFIER:\t22222222\nSequence Number: 11\nClass: S\nType: TEMP\n"
	entries := ParseErrpt([]byte(out), time.UTC)
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}
	if entries[0].Type != "PERM" || entries[1].Label != "SECOND" || entries[1].Sequence != 11 {
		t.Errorf("entries = %+v", entries)
	}
}
