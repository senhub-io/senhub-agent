package spec

import "testing"

func TestIsTargetUnderAnotherName(t *testing.T) {
	p := Probe{Params: []ParamSpec{
		{Key: "station", Kind: KindString, Destination: true, AlsoAccepts: []string{"depot"}},
		{Key: "host", Kind: KindString, AlsoAccepts: []string{"place"}},
		{Key: "detail", Kind: KindBool, AlsoAccepts: []string{"verbose"}},
	}}
	tests := []struct {
		name       string
		wantTarget bool
		wantKey    string
	}{
		{"station", true, "station"},
		{"depot", true, "station"},
		{"host", true, "host"},
		{"place", true, "host"},
		{"detail", false, "detail"},
		{"verbose", false, "detail"},
		{"unknown", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.IsTarget(tt.name); got != tt.wantTarget {
				t.Errorf("IsTarget(%q) = %v, want %v", tt.name, got, tt.wantTarget)
			}
			param, ok := p.Param(tt.name)
			if tt.wantKey == "" {
				if ok {
					t.Errorf("Param(%q) = %+v, %v, want not found", tt.name, param, ok)
				}
				return
			}
			if !ok || param.Key != tt.wantKey {
				t.Errorf("Param(%q) = %+v, %v, want key %q", tt.name, param, ok, tt.wantKey)
			}
		})
	}
}
