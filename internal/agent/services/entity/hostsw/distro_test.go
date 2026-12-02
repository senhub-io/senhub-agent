package hostsw

import (
	"strings"
	"testing"
)

func TestParseOSReleaseID(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{`ID="rhel"`, "rhel"},
		{"ID=Debian", "debian"},
		{"NAME=\"Some OS\"\nID=centos\n", "centos"},
		{"NAME=\"Some OS\"\n", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := parseOSReleaseID(strings.NewReader(tt.in)); got != tt.want {
			t.Errorf("parseOSReleaseID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
