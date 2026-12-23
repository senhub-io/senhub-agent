package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestAdoptedZabbixKeepsItsSecretRule(t *testing.T) {
	type adoptionCase struct {
		name       string
		change     func(map[string]any)
		wantPrefix string
	}

	baseParams := func(withTLS bool) map[string]any {
		params := map[string]any{
			"server":   "zabbix.example.com:10051",
			"hostname": "web-01",
		}
		if withTLS {
			params["tls"] = map[string]any{
				"enabled":   true,
				"cert_file": "/etc/x/cert.pem",
				"key_file":  "/etc/x/key.pem",
			}
		}
		return params
	}

	runTable := func(t *testing.T, withTLS bool, tests []adoptionCase) {
		t.Helper()
		for _, tc := range tests {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				config := "config_version: 3\n" +
					"agent:\n" +
					"  key: \"11111111-2222-4333-8444-555555555555\"\n" +
					"probes: []\n" +
					"storage:\n" +
					"  - name: zabbix\n" +
					"    params:\n" +
					"      server: \"zabbix.example.com:10051\"\n" +
					"      hostname: \"web-01\"\n"
				if withTLS {
					config += "      tls:\n" +
						"        enabled: true\n" +
						"        cert_file: \"/etc/x/cert.pem\"\n" +
						"        key_file: \"/etc/x/key.pem\"\n"
				}

				path := filepath.Join(t.TempDir(), "agent.yaml")
				if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}

				local := &configuration.StorageConfig{
					Name:   "zabbix",
					Params: baseParams(withTLS),
				}
				managed := extension.ManagedOutput{
					Name:    "zabbix",
					Type:    "zabbix",
					Enabled: true,
					Params:  baseParams(false),
				}
				tc.change(managed.Params)

				got := configuration.OutputAdoptionRefusal(local, managed, path)
				if tc.wantPrefix == "" {
					if got != "" {
						t.Fatalf("OutputAdoptionRefusal() = %q, want no refusal", got)
					}
				} else if !strings.HasPrefix(got, tc.wantPrefix) {
					t.Fatalf("OutputAdoptionRefusal() = %q, want prefix %q", got, tc.wantPrefix)
				}
			})
		}
	}

	runTable(t, true, []adoptionCase{
		{
			name:       "hostname changed",
			change:     func(params map[string]any) { params["hostname"] = "web-02" },
			wantPrefix: "adopt_retarget_with_local_secret:",
		},
		{
			name:   "hostname unchanged",
			change: func(params map[string]any) { params["hostname"] = "web-01" },
		},
		{
			name:   "interval changed",
			change: func(params map[string]any) { params["interval"] = "30s" },
		},
		{
			name:       "server changed",
			change:     func(params map[string]any) { params["server"] = "other.example.com:10051" },
			wantPrefix: "adopt_retarget_with_local_secret:",
		},
	})

	t.Run("without TLS", func(t *testing.T) {
		runTable(t, false, []adoptionCase{
			{
				name:   "hostname changed without a local secret",
				change: func(params map[string]any) { params["hostname"] = "web-02" },
			},
		})
	})
}
