package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
)

func takenPortSet(ports ...int) map[int]bool {
	taken := make(map[int]bool, len(ports))
	for _, port := range ports {
		taken[port] = true
	}
	return taken
}

func TestChooseDefaultHTTPPort(t *testing.T) {
	const bindAddress = "192.0.2.10"

	tests := []struct {
		name      string
		taken     map[int]bool
		want      int
		wantCalls int
		wantErr   bool
	}{
		{name: "none taken", taken: takenPortSet(), want: 8080, wantCalls: 1},
		{name: "8080 taken", taken: takenPortSet(8080), want: 8081, wantCalls: 2},
		{name: "8080 through 8082 taken", taken: takenPortSet(8080, 8081, 8082), want: 8083, wantCalls: 4},
		{name: "8080 through 8088 taken", taken: takenPortSet(8080, 8081, 8082, 8083, 8084, 8085, 8086, 8087, 8088), want: 8089, wantCalls: 10},
		{name: "all taken", taken: takenPortSet(8080, 8081, 8082, 8083, 8084, 8085, 8086, 8087, 8088, 8089), wantCalls: 10, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []int
			check := func(address string, port int) error {
				if address != bindAddress {
					t.Errorf("check address = %q, want %q", address, bindAddress)
				}
				calls = append(calls, port)
				if tt.taken[port] {
					return fmt.Errorf("port %d: %w", port, syscall.EADDRINUSE)
				}
				return nil
			}

			got, err := chooseDefaultHTTPPort(bindAddress, check)
			if tt.wantErr {
				if err == nil {
					t.Fatal("chooseDefaultHTTPPort() error = nil, want an error")
				}
				if !strings.Contains(err.Error(), "8080 to 8089") {
					t.Errorf("error = %q, want it to contain %q", err, "8080 to 8089")
				}
				if !errors.Is(err, syscall.EADDRINUSE) {
					t.Errorf("errors.Is(%v, EADDRINUSE) = false", err)
				}
			} else {
				if err != nil {
					t.Fatalf("chooseDefaultHTTPPort() error = %v", err)
				}
				if got != tt.want {
					t.Errorf("chooseDefaultHTTPPort() = %d, want %d", got, tt.want)
				}
			}

			if len(calls) != tt.wantCalls {
				t.Errorf("check called %d times (%v), want %d", len(calls), calls, tt.wantCalls)
			}
			for i, port := range calls {
				if want := defaultHTTPPort + i; port != want {
					t.Errorf("call %d used port %d, want %d", i, port, want)
				}
				if port < defaultHTTPPort || port > lastDefaultHTTPPort {
					t.Errorf("check tried out-of-range port %d", port)
				}
			}
		})
	}
}

func TestChooseInstallHTTPPort(t *testing.T) {
	t.Run("default taken without configuration", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "agent.yaml")
		args := &cliArgs.ParsedArgs{}
		check := func(address string, port int) error {
			if address != defaultHTTPBindAddress {
				t.Errorf("check address = %q, want %q", address, defaultHTTPBindAddress)
			}
			if port == defaultHTTPPort {
				return fmt.Errorf("port %d: %w", port, syscall.EADDRINUSE)
			}
			return nil
		}

		if err := chooseInstallHTTPPort(args, configPath, check); err != nil {
			t.Fatalf("chooseInstallHTTPPort() error = %v", err)
		}
		if args.HttpPort != 8081 {
			t.Errorf("HttpPort = %d, want 8081", args.HttpPort)
		}
		if args.HttpPortInsteadOf != 8080 {
			t.Errorf("HttpPortInsteadOf = %d, want 8080", args.HttpPortInsteadOf)
		}
	})

	t.Run("port asked", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "agent.yaml")
		args := &cliArgs.ParsedArgs{HttpPort: 9080}
		called := false
		check := func(string, int) error {
			called = true
			return nil
		}

		if err := chooseInstallHTTPPort(args, configPath, check); err != nil {
			t.Fatalf("chooseInstallHTTPPort() error = %v", err)
		}
		if called {
			t.Error("check was called for an operator-selected port")
		}
		if args.HttpPort != 9080 || args.HttpPortInsteadOf != 0 {
			t.Errorf("args changed: HttpPort = %d, HttpPortInsteadOf = %d", args.HttpPort, args.HttpPortInsteadOf)
		}
	})

	t.Run("HTTPS", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "agent.yaml")
		args := &cliArgs.ParsedArgs{EnableHttps: true}
		called := false
		check := func(string, int) error {
			called = true
			return nil
		}

		if err := chooseInstallHTTPPort(args, configPath, check); err != nil {
			t.Fatalf("chooseInstallHTTPPort() error = %v", err)
		}
		if called {
			t.Error("check was called for HTTPS")
		}
		if args.HttpPort != 0 || args.HttpPortInsteadOf != 0 {
			t.Errorf("args changed: HttpPort = %d, HttpPortInsteadOf = %d", args.HttpPort, args.HttpPortInsteadOf)
		}
	})

	t.Run("configuration present", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "agent.yaml")
		if err := os.WriteFile(configPath, []byte("existing configuration\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args := &cliArgs.ParsedArgs{}
		called := false
		check := func(string, int) error {
			called = true
			return nil
		}

		if err := chooseInstallHTTPPort(args, configPath, check); err != nil {
			t.Fatalf("chooseInstallHTTPPort() error = %v", err)
		}
		if called {
			t.Error("check was called with an existing configuration")
		}
		if args.HttpPort != 0 || args.HttpPortInsteadOf != 0 {
			t.Errorf("args changed: HttpPort = %d, HttpPortInsteadOf = %d", args.HttpPort, args.HttpPortInsteadOf)
		}
	})
}
