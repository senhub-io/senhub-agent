package configuration

import "testing"

func requireTransientMasked(t *testing.T, value string) {
	t.Helper()
	in := "before " + value + " after"
	if got := maskSubstituted(in); got != "before *** after" {
		t.Fatalf("transient value was not masked: %q", got)
	}
}

func requireTransientUnmasked(t *testing.T, value string) {
	t.Helper()
	in := "before " + value + " after"
	if got := maskSubstituted(in); got != in {
		t.Fatalf("released value is still masked: %q", got)
	}
}

func TestMaskTransientRelease(t *testing.T) {
	const value = "transient-release-71c4e8"
	release := MaskTransient(value)
	t.Cleanup(release)

	requireTransientMasked(t, value)
	release()
	release()
	requireTransientUnmasked(t, value)
}

func TestMaskTransientReferenceCount(t *testing.T) {
	const value = "transient-shared-29af60"
	first := MaskTransient(value)
	second := MaskTransient(value)
	t.Cleanup(first)
	t.Cleanup(second)

	first()
	requireTransientMasked(t, value)
	second()
	requireTransientUnmasked(t, value)
}

func TestMaskTransientRecordedValueRemainsMasked(t *testing.T) {
	const value = "transient-recorded-b518d2"
	RecordSubstituted(value)
	release := MaskTransient(value)
	t.Cleanup(release)

	release()
	requireTransientMasked(t, value)
}

func TestMaskTransientSurvivesRotate(t *testing.T) {
	const value = "transient-rotate-63e0a9"
	release := MaskTransient(value)
	t.Cleanup(release)

	substituted.rotate(map[string]struct{}{})
	requireTransientMasked(t, value)
	release()
	requireTransientUnmasked(t, value)
}
