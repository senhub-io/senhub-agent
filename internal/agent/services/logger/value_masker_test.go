package logger

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestValueMaskerAppliesToJSONAndText(t *testing.T) {
	t.Cleanup(func() { SetValueMasker(nil) })
	SetValueMasker(func(s string) string {
		return strings.ReplaceAll(s, "s3cret-value", "***")
	})

	var buf bytes.Buffer
	w := NewMaskingWriter(&buf)

	_, err := w.Write([]byte(`{"level":"info","message":"dial with s3cret-value","detail":"x s3cret-value"}` + "\n"))
	if err != nil {
		t.Fatalf("Write(JSON) error: %v", err)
	}

	var record map[string]interface{}
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &record); err != nil {
		t.Fatalf("unmarshal masked JSON %q: %v", buf.String(), err)
	}
	for _, field := range []string{"message", "detail"} {
		value, ok := record[field].(string)
		if !ok {
			t.Fatalf("%s = %#v, want string", field, record[field])
		}
		if strings.Contains(value, "s3cret-value") {
			t.Errorf("%s still contains unmasked value: %q", field, value)
		}
		if !strings.Contains(value, "***") {
			t.Errorf("%s does not contain replacement: %q", field, value)
		}
	}

	buf.Reset()
	if _, err := w.Write([]byte("non-JSON line with s3cret-value\n")); err != nil {
		t.Fatalf("Write(text) error: %v", err)
	}
	if got := buf.String(); strings.Contains(got, "s3cret-value") || !strings.Contains(got, "***") {
		t.Errorf("text was not value-masked: %q", got)
	}
}

func TestSetValueMaskerNilRemovesMasker(t *testing.T) {
	t.Cleanup(func() { SetValueMasker(nil) })
	SetValueMasker(func(s string) string {
		return strings.ReplaceAll(s, "plainword-xyz", "***")
	})
	SetValueMasker(nil)

	var buf bytes.Buffer
	w := NewMaskingWriter(&buf)
	if _, err := w.Write([]byte("plainword-xyz\n")); err != nil {
		t.Fatalf("Write() error: %v", err)
	}

	got := buf.String()
	if !strings.Contains(got, "plainword-xyz") {
		t.Errorf("output lost value after masker removal: %q", got)
	}
	if strings.Contains(got, "***") {
		t.Errorf("output still contains masker replacement after removal: %q", got)
	}
}
