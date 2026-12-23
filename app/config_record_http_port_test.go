package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"senhub-agent.go/internal/cliexit"
)

func TestRunConfigRecordHTTPPort(t *testing.T) {
	const agentYAML = "agent:\n  key: \"11111111-2222-4333-8444-555555555555\"\n"
	const httpFragment = "http:\n  port: 8081\n  bind_address: \"127.0.0.1\"\n  endpoints: [\"prtg\"]\n"

	tests := []struct {
		name       string
		fragment   string
		omitAgent  bool
		args       []string
		recordErr  error
		wantExit   int
		wantRecord bool
		wantPort   int
		wantOutput string
	}{
		{
			name:       "records configured port",
			fragment:   httpFragment,
			wantExit:   cliexit.OK,
			wantRecord: true,
			wantPort:   8081,
			wantOutput: "HTTP port in the configuration: 8081\n",
		},
		{
			name:       "defaults when port is absent",
			fragment:   "http:\n  bind_address: \"127.0.0.1\"\n  endpoints: [\"prtg\"]\n",
			wantExit:   cliexit.OK,
			wantRecord: true,
			wantPort:   defaultHTTPPort,
			wantOutput: "HTTP port in the configuration: 8080\n",
		},
		{
			name:     "rejects non-integer port",
			fragment: "http:\n  port: \"abc\"\n",
			wantExit: cliexit.Failure,
		},
		{
			name:      "missing agent configuration",
			fragment:  httpFragment,
			omitAgent: true,
			wantExit:  cliexit.Failure,
		},
		{
			name:     "missing http output",
			fragment: "otlp:\n  endpoint: \"192.0.2.10:4317\"\n",
			wantExit: cliexit.Failure,
		},
		{
			name:       "record failure",
			fragment:   httpFragment,
			recordErr:  errors.New("write failed"),
			wantExit:   cliexit.Failure,
			wantRecord: true,
			wantPort:   8081,
		},
		{
			name:     "unknown flag",
			fragment: httpFragment,
			args:     []string{"--unknown"},
			wantExit: cliexit.Failure,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			strategiesDir := filepath.Join(dir, "strategies.d")
			if err := os.Mkdir(strategiesDir, 0o750); err != nil {
				t.Fatal(err)
			}

			agentPath := filepath.Join(dir, "agent.yaml")
			if !tt.omitAgent {
				if err := os.WriteFile(agentPath, []byte(agentYAML), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			fragmentPath := filepath.Join(strategiesDir, "00-http.yaml")
			if err := os.WriteFile(fragmentPath, []byte(tt.fragment), 0o600); err != nil {
				t.Fatal(err)
			}

			args := tt.args
			if args == nil {
				args = []string{"--config-path", agentPath}
			}

			var out strings.Builder
			recordCalls := 0
			recordedPort := 0
			record := func(port int) error {
				recordCalls++
				recordedPort = port
				return tt.recordErr
			}

			if got := runConfigRecordHTTPPort(args, &out, record); got != tt.wantExit {
				t.Fatalf("exit code = %d, want %d; output: %s", got, tt.wantExit, out.String())
			}

			if tt.wantRecord {
				if recordCalls != 1 {
					t.Fatalf("record calls = %d, want 1", recordCalls)
				}
				if recordedPort != tt.wantPort {
					t.Errorf("recorded port = %d, want %d", recordedPort, tt.wantPort)
				}
			} else if recordCalls != 0 {
				t.Fatalf("record calls = %d, want 0", recordCalls)
			}

			if tt.wantExit == cliexit.OK {
				if got := out.String(); got != tt.wantOutput {
					t.Errorf("output = %q, want %q", got, tt.wantOutput)
				}
			}
		})
	}
}
