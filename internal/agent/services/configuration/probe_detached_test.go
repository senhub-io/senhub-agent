package configuration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDetachedProbeSecretParams(t *testing.T) {
	const marker = "local-value"
	const validContents = "- name: cache\n  type: redis\n  params:\n    host: db1\n    password: MARKER\n"

	tests := []struct {
		name      string
		file      string
		contents  string
		probeType string
		want      []string
		wantErr   bool
	}{
		{
			name:     "detached file",
			file:     "probes.d/20-cache.yaml.detached",
			contents: validContents,
			want:     []string{"password"},
		},
		{
			name:     "live file",
			file:     "probes.d/20-cache.yaml",
			contents: validContents,
			want:     []string{"password"},
		},
		{
			name: "environment variable parameter",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    host: db1\n" +
				"    username: \"${env:REDIS_USER}\"\n",
			want: []string{"username"},
		},
		{
			name: "nested sensitive parameter",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    host: db1\n" +
				"    tls: {key_password: MARKER}\n",
			want: []string{"tls"},
		},
		{
			name: "no sensitive parameters",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    host: db1\n",
		},
		{
			name: "no params key",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: redis\n",
		},
		{
			name:      "unknown probe type",
			file:      "probes.d/20-cache.yaml.detached",
			probeType: "unknown_type",
			contents: "- name: cache\n" +
				"  type: unknown_type\n" +
				"  params:\n" +
				"    password: MARKER\n",
			want: []string{"password"},
		},
		{
			name:    "missing file",
			file:    "probes.d/20-cache.yaml.detached",
			wantErr: true,
		},
		{
			name:     "unparsable YAML",
			file:     "probes.d/20-cache.yaml.detached",
			contents: "- name: [MARKER\n",
			wantErr:  true,
		},
		{
			name: "two probes",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    password: MARKER\n" +
				"- name: other\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    host: db2\n",
			wantErr: true,
		},
		{
			name: "wrong probe name",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: other\n" +
				"  type: redis\n" +
				"  params:\n" +
				"    password: MARKER\n",
			wantErr: true,
		},
		{
			name: "wrong probe type",
			file: "probes.d/20-cache.yaml.detached",
			contents: "- name: cache\n" +
				"  type: mysql\n" +
				"  params:\n" +
				"    password: MARKER\n",
			wantErr: true,
		},
		{
			name:     "wrong probes directory",
			file:     "strategies.d/20-cache.yaml.detached",
			contents: validContents,
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join(dir, "agent.yaml")
			if err := os.WriteFile(configPath, []byte("config_version: 3\nagent:\n  log_level: info\n"), 0o600); err != nil {
				t.Fatalf("write agent.yaml: %v", err)
			}

			if tc.contents != "" {
				path := filepath.Join(dir, tc.file)
				if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
					t.Fatalf("create probe directory: %v", err)
				}
				contents := strings.ReplaceAll(tc.contents, "MARKER", marker)
				if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
					t.Fatalf("write probe file: %v", err)
				}
			}

			probeType := tc.probeType
			if probeType == "" {
				probeType = "redis"
			}

			got, err := DetachedProbeSecretParams(configPath, tc.file, "cache", probeType)
			if tc.wantErr && err == nil {
				t.Errorf("DetachedProbeSecretParams() error = nil, want error")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("DetachedProbeSecretParams() unexpected error: %v", err)
			}
			if err != nil && got != nil {
				t.Errorf("DetachedProbeSecretParams() names = %v on error, want nil", got)
			}
			for _, name := range got {
				if strings.Contains(name, marker) {
					t.Errorf("returned name %q contains marker", name)
				}
			}
			if err != nil && strings.Contains(err.Error(), marker) {
				t.Errorf("error text contains marker: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("DetachedProbeSecretParams() names = %v, want %v", got, tc.want)
			}
		})
	}
}
