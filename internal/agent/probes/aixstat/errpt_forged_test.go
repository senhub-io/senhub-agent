package aixstat

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseErrptFirstIgnoresForgedDetailData(t *testing.T) {
	out := readErrptTestdata(t, "errpt_l_1874_forged.txt")
	loc := time.FixedZone("CET", 3600)

	entry, ok := ParseErrptFirst(out, loc)
	if !ok {
		t.Fatal("ParseErrptFirst returned ok=false")
	}
	if entry.Sequence != 1874 {
		t.Errorf("Sequence = %d, want 1874", entry.Sequence)
	}
	if entry.Label != "SC_DISK_ERR2" {
		t.Errorf("Label = %q, want %q", entry.Label, "SC_DISK_ERR2")
	}
	if entry.Description != "DISK OPERATION ERROR" {
		t.Errorf("Description = %q, want %q", entry.Description, "DISK OPERATION ERROR")
	}
}

func TestParseErrptFirstReadsSingleEntry(t *testing.T) {
	out := readErrptTestdata(t, "errpt_l_1873.txt")
	loc := time.FixedZone("CET", 3600)

	entry, ok := ParseErrptFirst(out, loc)
	if !ok {
		t.Fatal("ParseErrptFirst returned ok=false")
	}
	if entry.Sequence != 1873 {
		t.Errorf("Sequence = %d, want 1873", entry.Sequence)
	}
	if entry.Label != "ERRLOG_ON" {
		t.Errorf("Label = %q, want %q", entry.Label, "ERRLOG_ON")
	}
}

func TestParseErrptBulkReturnsForgedCandidate(t *testing.T) {
	out := readErrptTestdata(t, "errpt_a_forged.txt")
	loc := time.FixedZone("CET", 3600)

	// Bulk parsing only discovers candidates: Detail Data can forge a boundary
	// that is indistinguishable from a real entry in the combined listing.
	entries := ParseErrpt(out, loc)
	want := []uint64{1874, 999999, 1873}
	if len(entries) != len(want) {
		t.Fatalf("len(entries) = %d, want %d", len(entries), len(want))
	}
	for i, sequence := range want {
		if entries[i].Sequence != sequence {
			t.Errorf("entries[%d].Sequence = %d, want %d", i, entries[i].Sequence, sequence)
		}
	}
}

func TestParseErrptIgnoresNonBoundarySeparatorInDescription(t *testing.T) {
	out := []byte(`---------------------------------------------------------------------------
LABEL:		SC_DISK_ERR2
Sequence Number: 1874
Description
FIRST LINE
----------
NOT A LABEL
SECOND LINE
`)
	loc := time.FixedZone("CET", 3600)

	entries := ParseErrpt(out, loc)
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	if entries[0].Sequence != 1874 {
		t.Errorf("Sequence = %d, want 1874", entries[0].Sequence)
	}
	wantDescription := "FIRST LINE; NOT A LABEL; SECOND LINE"
	if entries[0].Description != wantDescription {
		t.Errorf("Description = %q, want %q", entries[0].Description, wantDescription)
	}
}

func TestParseErrptFirstRequiresSequence(t *testing.T) {
	loc := time.FixedZone("CET", 3600)

	t.Run("empty input", func(t *testing.T) {
		if _, ok := ParseErrptFirst(nil, loc); ok {
			t.Error("ParseErrptFirst returned ok=true for empty input")
		}
	})

	t.Run("missing sequence", func(t *testing.T) {
		out := []byte(`LABEL: NO_SEQUENCE
Description
ENTRY WITHOUT A SEQUENCE NUMBER
`)
		if _, ok := ParseErrptFirst(out, loc); ok {
			t.Error("ParseErrptFirst returned ok=true without a Sequence Number")
		}
	})
}

func readErrptTestdata(t *testing.T, name string) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("read testdata %s: %v", name, err)
	}
	return out
}

func TestParseErrptFirst_SectionTextCannotOverwriteHeader(t *testing.T) {
	out := "LABEL:\t\tREAL\nIDENTIFIER:\t11111111\nSequence Number: 10\nType: TEMP\n\n" +
		"VPD:\n        Manufacturer................IBM\n\n" +
		"Sequence Number: 999999\nType: PERM\n\nDescription\nREAL ENTRY\n"
	entry, ok := ParseErrptFirst([]byte(out), time.UTC)
	if !ok || entry.Sequence != 10 || entry.Type != "TEMP" || entry.Description != "REAL ENTRY" {
		t.Fatalf("ParseErrptFirst() = %+v, %t; want sequence 10, type TEMP, description REAL ENTRY", entry, ok)
	}
}
