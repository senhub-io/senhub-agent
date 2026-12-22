package otlp

import "testing"

func TestSplitEndpointSchemeRefusesOnlyMisleadingHosts(t *testing.T) {
	tests := []struct {
		raw          string
		wantErr      bool
		wantHostPort string
	}{
		{raw: "ok.example:x@evil.example", wantErr: true},
		{raw: "ok.example:1@evil.example", wantErr: true},
		{raw: "https://user@ok.example:4318", wantErr: true},
		{raw: "ok.example%2Fx:4317", wantErr: true},
		{raw: "192.0.2.1%3A4317", wantErr: true},
		{raw: "user%40ok.example:4317", wantErr: true},
		{raw: "[::1]%25x:4317", wantErr: true},
		{raw: "[ok.example%25x]:4317", wantErr: true},
		{raw: "192.0.2.1:4317#@ok.example", wantErr: true},
		{raw: "192.0.2.1:4317?@ok.example", wantErr: true},
		{raw: "dns:user@ok.example:4317", wantErr: true},
		{raw: "unix://ok.example/x", wantErr: true},
		{raw: "https://ok.example:4318/path", wantErr: true},
		{raw: "collector.example:4317", wantHostPort: "collector.example:4317"},
		{raw: "collector.example", wantHostPort: "collector.example"},
		{raw: ":4317", wantHostPort: ":4317"},
		{raw: "[::1]:4317", wantHostPort: "[::1]:4317"},
		{raw: "::1", wantHostPort: "::1"},
		{raw: "[fe80::1%eth0]:4317", wantHostPort: "[fe80::1%eth0]:4317"},
		{raw: "[fe80::1%25eth0]:4317", wantHostPort: "[fe80::1%25eth0]:4317"},
		{raw: "collector.example:otlp", wantHostPort: "collector.example:otlp"},
		{raw: "unix:/run/x.sock", wantHostPort: "unix:/run/x.sock"},
		{raw: "unix:/run/otel@1.sock", wantHostPort: "unix:/run/otel@1.sock"},
		{raw: "unix:x.sock", wantHostPort: "unix:x.sock"},
		{raw: "unix-abstract:otel", wantHostPort: "unix-abstract:otel"},
		{raw: "dns:collector.example:4317", wantHostPort: "dns:collector.example:4317"},
		{raw: "passthrough:collector.example:4317", wantHostPort: "passthrough:collector.example:4317"},
		{raw: "https://collector.example:4318", wantHostPort: "collector.example:4318"},
		{raw: "http://[fe80::1%25eth0]:4318", wantHostPort: "[fe80::1%eth0]:4318"},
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
