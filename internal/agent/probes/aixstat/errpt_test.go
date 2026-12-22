package aixstat

import (
	"testing"
	"time"
)

func TestParseErrptSummary(t *testing.T) {
	loc := time.FixedZone("CET", 3600)
	lines, parseErrors := ParseErrptSummary(readFixture(t, "errpt_summary.txt"), loc)
	if parseErrors != 0 {
		t.Fatalf("ParseErrptSummary() parseErrors = %d, want 0", parseErrors)
	}
	if len(lines) != 6 {
		t.Fatalf("ParseErrptSummary() returned %d lines, want 6", len(lines))
	}

	wantIdentifiers := []string{"B6267342", "B6267342", "DCB47997", "A6DF45AA", "9DBCFDEE", "C1A2B3C4"}
	for i, want := range wantIdentifiers {
		if lines[i].Identifier != want {
			t.Errorf("line %d Identifier = %q, want %q", i, lines[i].Identifier, want)
		}
	}

	wantFirst := ErrptSummaryLine{
		Identifier:   "B6267342",
		Time:         time.Date(2026, time.December, 22, 9, 41, 0, 0, loc),
		RawTime:      "1222094126",
		Type:         "P",
		Class:        "H",
		ResourceName: "hdisk3",
		Description:  "DISK OPERATION ERROR",
	}
	if lines[0] != wantFirst {
		t.Errorf("first line = %#v, want %#v", lines[0], wantFirst)
	}

	last := lines[5]
	if last.Identifier != "C1A2B3C4" {
		t.Errorf("last Identifier = %q, want C1A2B3C4", last.Identifier)
	}
	if last.Class != "S" {
		t.Errorf("last Class = %q, want S", last.Class)
	}
	if last.Type != "P" {
		t.Errorf("last Type = %q, want P", last.Type)
	}
	if last.ResourceName != "oracle" {
		t.Errorf("last ResourceName = %q, want oracle", last.ResourceName)
	}
	const wantDescription = "---------- LABEL: FORGED Sequence Number: 999999"
	if last.Description != wantDescription {
		t.Errorf("last Description = %q, want %q", last.Description, wantDescription)
	}
}

func TestParseErrptSummaryMalformed(t *testing.T) {
	lines, parseErrors := ParseErrptSummary(readFixture(t, "errpt_summary_malformed.txt"), time.UTC)
	if len(lines) != 1 {
		t.Errorf("ParseErrptSummary() returned %d lines, want 1", len(lines))
	}
	if parseErrors != 6 {
		t.Errorf("ParseErrptSummary() parseErrors = %d, want 6", parseErrors)
	}
}

func TestErrptSummaryLineKey(t *testing.T) {
	lines, parseErrors := ParseErrptSummary(readFixture(t, "errpt_summary.txt"), time.UTC)
	if parseErrors != 0 || len(lines) != 6 {
		t.Fatalf("ParseErrptSummary() = %d lines, %d parse errors; want 6 lines, 0 parse errors", len(lines), parseErrors)
	}

	if lines[0].Key() != lines[1].Key() {
		t.Error("identical lines have different keys")
	}

	unique := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		unique[line.Key()] = struct{}{}
	}
	if len(unique) != 5 {
		t.Errorf("got %d unique keys, want 5", len(unique))
	}
}

func TestErrptTypeName(t *testing.T) {
	tests := []struct {
		letter string
		want   string
	}{
		{letter: "P", want: "PERM"},
		{letter: "T", want: "TEMP"},
		{letter: "I", want: "INFO"},
		{letter: "U", want: "UNKN"},
		{letter: "X", want: "X"},
	}

	for _, tt := range tests {
		t.Run(tt.letter, func(t *testing.T) {
			if got := ErrptTypeName(tt.letter); got != tt.want {
				t.Errorf("ErrptTypeName(%q) = %q, want %q", tt.letter, got, tt.want)
			}
		})
	}
}

func TestErrptStartArg(t *testing.T) {
	loc := time.FixedZone("CET", 3600)
	tm := time.Date(2026, time.December, 22, 9, 41, 0, 0, loc)
	if got := ErrptStartArg(tm, loc); got != "1222094126" {
		t.Errorf("ErrptStartArg() = %q, want %q", got, "1222094126")
	}
}
