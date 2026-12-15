package capability

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestHasBit(t *testing.T) {
	tests := []struct {
		name string
		mask uint64
		bit  uint
		want bool
	}{
		{"bit 13 in 0x2000", 0x2000, 13, true},
		{"bit 12 not in 0x2000", 0x2000, 12, false},
		{"bit 13 not in 0", 0, 13, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasBit(tt.mask, tt.bit); got != tt.want {
				t.Errorf("hasBit(%#x, %d) = %v, want %v", tt.mask, tt.bit, got, tt.want)
			}
		})
	}
}

func TestHasEffective(t *testing.T) {
	tests := []struct {
		name   string
		status string
		err    error
		bit    uint
		want   bool
	}{
		{"NetRaw effective", "Name:\tsenhub-agent\nCapEff:\t0000000000002000\n", nil, NetRaw, true},
		{"empty effective set", "CapEff:\t0000000000000000\n", nil, NetRaw, false},
		{"no CapEff line", "Name:\tsenhub-agent\n", nil, NetRaw, false},
		{"read error", "", os.ErrNotExist, NetRaw, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orig := readStatus
			readStatus = func() (string, error) { return tt.status, tt.err }
			t.Cleanup(func() { readStatus = orig })
			if got := HasEffective(tt.bit); got != tt.want {
				t.Errorf("HasEffective(%d) = %v, want %v", tt.bit, got, tt.want)
			}
		})
	}
}

func TestClearAmbient(t *testing.T) {
	if err := ClearAmbient(); err != nil {
		if errors.Is(err, syscall.ENOTSUP) {
			t.Skip("AllThreadsSyscall needs a build without cgo")
		}
		t.Fatalf("ClearAmbient() = %v, want nil", err)
	}
	if runtime.GOOS != "linux" {
		return
	}
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatalf("reading /proc/self/status: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "CapAmb:") {
			got := strings.TrimSpace(strings.TrimPrefix(line, "CapAmb:"))
			if got != "0000000000000000" {
				t.Errorf("CapAmb = %s, want 0000000000000000", got)
			}
			return
		}
	}
	t.Error("no CapAmb line found in /proc/self/status")
}
