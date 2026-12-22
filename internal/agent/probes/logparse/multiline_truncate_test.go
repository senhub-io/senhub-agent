package logparse

import (
	"reflect"
	"strings"
	"testing"
)

func multilineConfigForTruncationTest(t *testing.T) MultilineConfig {
	t.Helper()
	var cfg MultilineConfig
	err := ParseMultiline(map[string]interface{}{
		"multiline": map[string]interface{}{
			"pattern": "^START",
			"match":   "after",
		},
	}, &cfg)
	if err != nil {
		t.Fatalf("ParseMultiline: %v", err)
	}
	return cfg
}

func TestAppendRecordsPassThroughTruncation(t *testing.T) {
	const maxLen = 8
	tests := []struct {
		name          string
		line          string
		wantTruncated bool
	}{
		{name: "over cap", line: strings.Repeat("x", maxLen+1), wantTruncated: true},
		{name: "exactly at cap", line: strings.Repeat("x", maxLen), wantTruncated: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := NewAssembler(MultilineConfig{}, maxLen)
			got := a.AppendRecords(tt.line)
			if len(got) != 1 {
				t.Fatalf("AppendRecords returned %d records, want 1", len(got))
			}
			if len(got[0].Text) != maxLen {
				t.Errorf("Text length = %d, want %d", len(got[0].Text), maxLen)
			}
			if got[0].Text != tt.line[:maxLen] {
				t.Errorf("Text = %q, want %q", got[0].Text, tt.line[:maxLen])
			}
			if got[0].Truncated != tt.wantTruncated {
				t.Errorf("Truncated = %t, want %t", got[0].Truncated, tt.wantTruncated)
			}
		})
	}
}

func TestAppendRecordsMultilineAfterTruncation(t *testing.T) {
	t.Run("single physical line over cap", func(t *testing.T) {
		const maxLen = 12
		a := NewAssembler(multilineConfigForTruncationTest(t), maxLen)
		overLong := "START " + strings.Repeat("x", maxLen)

		if got := a.AppendRecords(overLong); len(got) != 0 {
			t.Fatalf("first AppendRecords returned %v, want no completed records", got)
		}
		got := a.AppendRecords("START next")
		if len(got) != 1 {
			t.Fatalf("second AppendRecords returned %d records, want 1", len(got))
		}
		if got[0].Text != overLong[:maxLen] {
			t.Errorf("Text = %q, want %q", got[0].Text, overLong[:maxLen])
		}
		if !got[0].Truncated {
			t.Error("Truncated = false, want true for a record cut within a physical line")
		}

		pending := a.FlushRecords()
		if len(pending) != 1 || pending[0].Text != "START next" || pending[0].Truncated {
			t.Errorf("FlushRecords = %v, want the untruncated START next record", pending)
		}
	})

	t.Run("cut between lines loses no bytes", func(t *testing.T) {
		const maxLen = 16
		a := NewAssembler(multilineConfigForTruncationTest(t), maxLen)
		first := "START abc"
		continuation := "continuation"

		if got := a.AppendRecords(first); len(got) != 0 {
			t.Fatalf("first AppendRecords returned %v, want no completed records", got)
		}
		got := a.AppendRecords(continuation)
		if len(got) != 1 {
			t.Fatalf("second AppendRecords returned %d records, want 1", len(got))
		}
		if got[0].Text != first {
			t.Errorf("flushed Text = %q, want complete first line %q", got[0].Text, first)
		}
		if got[0].Truncated {
			t.Error("Truncated = true for a record cut between lines, want false")
		}

		pending := a.FlushRecords()
		if len(pending) != 1 || pending[0].Text != continuation {
			t.Fatalf("FlushRecords = %v, want the complete continuation record", pending)
		}
		if pending[0].Truncated {
			t.Error("pending continuation marked truncated, want false")
		}
	})
}

func TestFlushRecordsMarksPendingOverLongRecord(t *testing.T) {
	const maxLen = 10
	a := NewAssembler(multilineConfigForTruncationTest(t), maxLen)
	line := "START " + strings.Repeat("z", 20)

	if got := a.AppendRecords(line); len(got) != 0 {
		t.Fatalf("AppendRecords returned %v, want no completed records", got)
	}
	got := a.FlushRecords()
	if len(got) != 1 {
		t.Fatalf("FlushRecords returned %d records, want 1", len(got))
	}
	if got[0].Text != line[:maxLen] {
		t.Errorf("Text = %q, want %q", got[0].Text, line[:maxLen])
	}
	if !got[0].Truncated {
		t.Error("Truncated = false, want true")
	}
}

func TestAppendFlushMatchRecordTexts(t *testing.T) {
	const maxLen = 24
	tests := []struct {
		name      string
		multiline bool
		lines     []string
	}{
		{
			name:  "disabled",
			lines: []string{strings.Repeat("x", maxLen+1), "short"},
		},
		{
			name:      "multiline after",
			multiline: true,
			lines: []string{
				"START " + strings.Repeat("x", maxLen),
				" continuation",
				"START next",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cfg MultilineConfig
			if tt.multiline {
				cfg = multilineConfigForTruncationTest(t)
			}
			recordsAssembler := NewAssembler(cfg, maxLen)
			stringsAssembler := NewAssembler(cfg, maxLen)

			for _, line := range tt.lines {
				records := recordsAssembler.AppendRecords(line)
				var want []string
				for _, record := range records {
					want = append(want, record.Text)
				}
				if got := stringsAssembler.Append(line); !reflect.DeepEqual(got, want) {
					t.Errorf("Append(%q) = %v, want record texts %v", line, got, want)
				}
			}

			records := recordsAssembler.FlushRecords()
			var want []string
			for _, record := range records {
				want = append(want, record.Text)
			}
			if got := stringsAssembler.Flush(); !reflect.DeepEqual(got, want) {
				t.Errorf("Flush() = %v, want record texts %v", got, want)
			}
		})
	}
}
