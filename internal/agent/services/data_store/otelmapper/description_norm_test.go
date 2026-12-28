package otelmapper

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeDescription_Table(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"trim and collapse", " a\n\tb   c ", "a b c"},
		{"newlines and tabs", "x\n\n\ty\tz", "x y z"},
		{"invalid utf8 dropped", "bad\xffutf8", "badutf8"},
		{"already clean", "hello world", "hello world"},
	}
	for _, tc := range tests {
		got := normalizeDescription(tc.in)
		if got != tc.want {
			t.Errorf("%s: normalizeDescription(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestNormalizeDescription_RuneBoundaryCut(t *testing.T) {
	in := strings.Repeat("€", 200)
	got := normalizeDescription(in)
	want := strings.Repeat("€", 170)
	if got != want {
		t.Errorf("3-byte rune: got %q, want %q", got, want)
	}
	if len(got) != 510 {
		t.Errorf("3-byte rune: len(got) = %d, want 510", len(got))
	}
	if !utf8.ValidString(got) {
		t.Errorf("3-byte rune: got is not valid UTF-8")
	}
	if len(got) > 512 {
		t.Errorf("3-byte rune: len(got) = %d, exceeds 512", len(got))
	}

	in2 := strings.Repeat("é", 300)
	got2 := normalizeDescription(in2)
	want2 := strings.Repeat("é", 256)
	if got2 != want2 {
		t.Errorf("2-byte rune: got %q, want %q", got2, want2)
	}
	if len(got2) != 512 {
		t.Errorf("2-byte rune: len(got2) = %d, want 512", len(got2))
	}
	if !utf8.ValidString(got2) {
		t.Errorf("2-byte rune: got2 is not valid UTF-8")
	}
}

func TestNormalizeDescription_Deterministic(t *testing.T) {
	in := " multi   byte €\n\tstuff "
	first := normalizeDescription(in)
	second := normalizeDescription(in)
	if first != second {
		t.Errorf("normalizeDescription is not deterministic: %q != %q", first, second)
	}
}

func TestResolveTypedPassthrough_DescriptionNormalizedAndAttached(t *testing.T) {
	m := CacheMetric{
		MetricName:  "senhub.snmp.test",
		Value:       7,
		Tags:        map[string]string{"otel_type": "gauge"},
		Description: "  line one\nline two  ",
	}
	recs := resolveTypedPassthrough(m, "gauge", ResolveOptions{})
	if len(recs) != 1 {
		t.Fatalf("len(recs) = %d, want 1", len(recs))
	}
	if recs[0].Description != "line one line two" {
		t.Errorf("Description = %q, want %q", recs[0].Description, "line one line two")
	}
	if recs[0].Name != "senhub.snmp.test" {
		t.Errorf("Name = %q, want %q", recs[0].Name, "senhub.snmp.test")
	}
	if recs[0].Type != "gauge" {
		t.Errorf("Type = %q, want %q", recs[0].Type, "gauge")
	}
	if recs[0].Value != 7 {
		t.Errorf("Value = %v, want 7", recs[0].Value)
	}
}

func TestResolveTypedPassthrough_EmptyDescriptionFallsBack(t *testing.T) {
	m := CacheMetric{
		MetricName: "senhub.snmp.test",
		Value:      1,
		Tags:       map[string]string{"otel_type": "gauge"},
	}
	recs := resolveTypedPassthrough(m, "gauge", ResolveOptions{})
	if len(recs) != 1 {
		t.Fatalf("len(recs) = %d, want 1", len(recs))
	}
	if recs[0].Description != "pass-through metric (no transformer definition)" {
		t.Errorf("Description = %q, want %q", recs[0].Description, "pass-through metric (no transformer definition)")
	}
}
