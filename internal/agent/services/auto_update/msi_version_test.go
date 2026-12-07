package auto_update

import "testing"

func TestMsiVersionMatches(t *testing.T) {
	cases := []struct {
		productVersion string
		requested      string
		want           bool
	}{
		{"0.7.4", "0.7.4", true},
		{"0.7.4", "v0.7.4", true},
		{"0.7.4.0", "0.7.4", true},
		{"0.7.4.1", "0.7.4", false},
		{"0.7.3", "0.7.4", false},
		{"0.7.4", "0.7.4-beta.2", true},
		{"0.7.4", "0.7.4+integ.abc", true},
		{"0.7.40", "0.7.4", false},
		{"", "0.7.4", false},
		{"0.7", "0.7.4", false},
		{" 0.7.4 ", "0.7.4", true},
	}

	for _, tc := range cases {
		if got := msiVersionMatches(tc.productVersion, tc.requested); got != tc.want {
			t.Errorf("msiVersionMatches(%q, %q) = %v, want %v", tc.productVersion, tc.requested, got, tc.want)
		}
	}
}
