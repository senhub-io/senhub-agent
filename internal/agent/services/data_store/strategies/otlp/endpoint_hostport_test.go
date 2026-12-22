package otlp

import "testing"

func TestSplitEndpointSchemeRefusesAmbiguousHosts(t *testing.T) {
	tests := []struct {
		raw          string
		wantErr      bool
		wantHostPort string
	}{
		{raw: "ok.example:x@evil.example", wantErr: true},
		{raw: "ok.example:1@evil.example", wantErr: true},
		{raw: "https://user@ok.example:4318", wantErr: true},
		{raw: "ok.example:0", wantErr: true},
		{raw: "ok.example:abc", wantErr: true},
		{raw: "https://ok.example:0", wantErr: true},
		{raw: "ok.example/path:4317", wantErr: true},
		{raw: "collector.example:4317", wantHostPort: "collector.example:4317"},
		{raw: "collector.example", wantHostPort: "collector.example"},
		{raw: "https://collector.example:4318", wantHostPort: "collector.example:4318"},
		{raw: "[::1]:4317", wantHostPort: "[::1]:4317"},
	}

	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			hostPort, _, err := splitEndpointScheme(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("splitEndpointScheme(%q) returned no error, want error", tt.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("splitEndpointScheme(%q) returned unexpected error: %v", tt.raw, err)
			}
			if hostPort != tt.wantHostPort {
				t.Errorf("splitEndpointScheme(%q) hostPort = %q, want %q", tt.raw, hostPort, tt.wantHostPort)
			}
		})
	}
}
