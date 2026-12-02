package common

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeCandidateFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

func TestHostIDCandidatesFromLinuxBothFiles(t *testing.T) {
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	writeCandidateFile(t, productPath, "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE\n")
	writeCandidateFile(t, machinePath, "0123456789abcdef0123456789abcdef\n")

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	want := []string{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "01234567-89ab-cdef-0123-456789abcdef"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromUnreadableProductUUID(t *testing.T) {
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	if err := os.Mkdir(productPath, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeCandidateFile(t, machinePath, "0123456789abcdef0123456789abcdef\n")

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if complete {
		t.Fatalf("complete = true, want false")
	}
	want := []string{"01234567-89ab-cdef-0123-456789abcdef"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromUnreadableProductUUIDChmod(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 is still readable by root")
	}
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	writeCandidateFile(t, productPath, "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee\n")
	writeCandidateFile(t, machinePath, "0123456789abcdef0123456789abcdef\n")
	if err := os.Chmod(productPath, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if complete {
		t.Fatalf("complete = true, want false")
	}
	want := []string{"01234567-89ab-cdef-0123-456789abcdef"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromMissingProductUUID(t *testing.T) {
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	writeCandidateFile(t, machinePath, "0123456789abcdef0123456789abcdef\n")

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	want := []string{"01234567-89ab-cdef-0123-456789abcdef"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromWrongLengthMachineIDIgnored(t *testing.T) {
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	writeCandidateFile(t, productPath, "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE\n")
	writeCandidateFile(t, machinePath, "tooshort\n")

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	want := []string{"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromDeduplicates(t *testing.T) {
	dir := t.TempDir()
	productPath := filepath.Join(dir, "product_uuid")
	machinePath := filepath.Join(dir, "machine-id")
	writeCandidateFile(t, productPath, "1A2B3C4D-5E6F-4A7B-8C9D-0E1F2A3B4C5D\n")
	writeCandidateFile(t, machinePath, "1a2b3c4d5e6f4a7b8c9d0e1f2a3b4c5d\n")

	ids, complete := hostIDCandidatesFrom(productPath, machinePath, "linux")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	want := []string{"1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromConfiguredEnv(t *testing.T) {
	t.Setenv("SENHUB_HOST_ID", "11111111222233334444555566667777")
	dir := t.TempDir()
	ids, complete := hostIDCandidatesFrom(filepath.Join(dir, "product_uuid"), filepath.Join(dir, "machine-id"), "linux")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	want := []string{"11111111-2222-3333-4444-555566667777"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestHostIDCandidatesFromNonLinux(t *testing.T) {
	ids, complete := hostIDCandidatesFrom("", "", "windows")
	if !complete {
		t.Fatalf("complete = false, want true")
	}
	if len(ids) != 1 || ids[0] == "" {
		info, err := cachedHostInfo()
		if err != nil {
			t.Skipf("cachedHostInfo unavailable: %v", err)
		}
		t.Fatalf("ids = %v, want the single derived host id %q", ids, info.HostID)
	}
}
