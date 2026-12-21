package filetail

import "testing"

func TestPollsByDefault(t *testing.T) {
	tests := []struct {
		goos string
		want bool
	}{
		{goos: "linux", want: false},
		{goos: "darwin", want: false},
		{goos: "freebsd", want: false},
		{goos: "windows", want: true},
		{goos: "aix", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			got := pollsByDefault(tt.goos)
			if got != tt.want {
				t.Errorf("pollsByDefault(%q) = %t, want %t", tt.goos, got, tt.want)
			}
		})
	}
}
