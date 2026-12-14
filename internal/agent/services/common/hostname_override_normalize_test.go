package common

import "testing"

// An operator's host.name takes the same form as a detected one, so the
// name a host carries cannot change spelling with who wrote it.
func TestSetHostNameOverride_Normalizes(t *testing.T) {
	t.Cleanup(func() { SetHostNameOverride("") })
	cases := map[string]string{
		"SRV-WIN-01":           "srv-win-01",
		"web-01.example.net.":  "web-01.example.net",
		"  Dash.Example.COM  ": "dash.example.com",
	}
	for in, want := range cases {
		SetHostNameOverride(in)
		if got := HostNameOverride(); got != want {
			t.Errorf("override %q: got %q, want %q", in, got, want)
		}
		if got := canonicalHostname("other"); got != want {
			t.Errorf("canonical with override %q: got %q, want %q", in, got, want)
		}
	}
}
