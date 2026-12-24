package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	gnet "github.com/shirou/gopsutil/v3/net"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/cliexit"
)

func portCheckWithListener(t *testing.T, address string) func(string, int) error {
	t.Helper()
	return portCheckFor("windows", func(string, int) error { return nil }, func() ([]gnet.ConnectionStat, error) {
		return []gnet.ConnectionStat{
			{Status: "LISTEN", Laddr: gnet.Addr{IP: address, Port: 8080}},
			{Status: "LISTEN", Laddr: gnet.Addr{IP: "127.0.0.1", Port: 9191}},
		}, nil
	}, io.Discard)
}

func TestPortCheckForReadsTheListenersOnWindowsOnly(t *testing.T) {
	if err := portCheckWithListener(t, "0.0.0.0")("127.0.0.1", 8080); err == nil {
		t.Fatal("Windows port check succeeded while a wildcard listener held the port")
	}

	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			listed := false
			check := portCheckFor(goos, func(string, int) error { return nil }, func() ([]gnet.ConnectionStat, error) {
				listed = true
				return nil, nil
			}, io.Discard)
			if err := check("127.0.0.1", 8080); err != nil {
				t.Fatalf("port check failed: %v", err)
			}
			if listed {
				t.Fatal("port check read the listeners")
			}
		})
	}
}

func TestConfigInitRefusesAnExplicitPortHeldOnAllAddresses(t *testing.T) {
	for _, address := range []string{"0.0.0.0", "127.0.0.1"} {
		t.Run(address, func(t *testing.T) {
			dir := t.TempDir()
			env := defaultInitEnv()
			env.checkPort = portCheckWithListener(t, address)
			env.generate = func(*cliArgs.ParsedArgs) error {
				t.Fatal("configuration generated for a held port")
				return nil
			}

			var out strings.Builder
			code := runConfigInit([]string{"--config-path", filepath.Join(dir, "agent.yaml"), "--http-port", "8080"}, &out, env)
			if code != cliexit.Failure {
				t.Fatalf("runConfigInit code = %v, want %v; output: %s", code, cliexit.Failure, out.String())
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("configuration directory is not empty: %v", entries)
			}
		})
	}
}

func TestChooseHTTPPortSeesAListenerOnAllAddresses(t *testing.T) {
	for _, answers := range []bool{false, true} {
		t.Run(fmt.Sprintf("agentAnswers=%t", answers), func(t *testing.T) {
			config := newChooseHTTPPortTestConfig(t, strings.Replace(chooseHTTPPortTestHTTPYAML, "8080", "9191", 1))
			env := defaultChooseHTTPPortEnv()
			env.checkPort = portCheckWithListener(t, "0.0.0.0")
			env.agentAnswers = func(string) bool { return answers }

			code, out := invokeChooseHTTPPort(config.agentPath, env)
			want := cliexit.Failure
			if answers {
				want = cliexit.Unchanged
			}
			if code != want {
				t.Fatalf("runConfigChooseHTTPPort code = %v, want %v; output: %s", code, want, out)
			}
			config.assertUnchanged(t)
		})
	}
}

func TestInstallPortWarningSeesAListenerOnAllAddresses(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "agent.yaml")
	check := portCheckWithListener(t, "0.0.0.0")

	warning := installPortWarning(&cliArgs.ParsedArgs{HttpPort: 8080}, configPath, check)
	if !strings.Contains(warning, "0.0.0.0:8080") {
		t.Fatalf("installPortWarning() = %q, want the wildcard listener address", warning)
	}
	if got := installPortWarning(&cliArgs.ParsedArgs{HttpPort: 8081}, configPath, check); got != "" {
		t.Fatalf("installPortWarning() for a free port = %q", got)
	}
	if got := installPortWarning(&cliArgs.ParsedArgs{HttpPort: 0}, configPath, check); got != warning {
		t.Fatalf("installPortWarning() for the default port = %q, want %q", got, warning)
	}
	if got := installPortWarning(&cliArgs.ParsedArgs{EnableHttps: true, HttpsPort: 9191}, configPath, check); got == "" {
		t.Fatal("installPortWarning() missed a held HTTPS port")
	}
}

func TestDoctorPortHeldOnAllAddresses(t *testing.T) {
	t.Run("stopped agent", func(t *testing.T) {
		d := healthyDoctorDeps()
		d.portFree = portCheckWithListener(t, "0.0.0.0")
		d.status = func() statusResult { return statusResult{serviceState: "stopped", notRunning: true} }
		checks := runDoctorChecks(d)
		expectLevel(t, checks, "config.http_port", levelFail)
		if !strings.Contains(fmt.Sprint(checks), "0.0.0.0:8080") {
			t.Fatalf("doctor results do not contain the listener address: %v", checks)
		}
	})

	t.Run("running agent", func(t *testing.T) {
		d := healthyDoctorDeps()
		d.portFree = portCheckWithListener(t, "0.0.0.0")
		checks := runDoctorChecks(d)
		expectLevel(t, checks, "config.http_port", levelOK)
		if !strings.Contains(fmt.Sprint(checks), "running agent") {
			t.Fatalf("doctor results do not explain that the agent answers: %v", checks)
		}
	})

	t.Run("agent answers on second status call", func(t *testing.T) {
		d := healthyDoctorDeps()
		d.portFree = portCheckWithListener(t, "0.0.0.0")
		status := d.status
		calls := 0
		d.status = func() statusResult {
			calls++
			if calls == 1 {
				return statusResult{serviceState: "stopped", notRunning: true}
			}
			return status()
		}
		checks := runDoctorChecks(d)
		expectLevel(t, checks, "config.http_port", levelOK)
		if calls < 2 {
			t.Fatalf("status called %d times, want at least 2", calls)
		}
	})
}

func TestWantedPortChecksShareOneFunction(t *testing.T) {
	want := reflect.ValueOf(checkHTTPPortFree).Pointer()
	checks := map[string]func(string, int) error{
		"init":   defaultInitEnv().checkPort,
		"choose": defaultChooseHTTPPortEnv().checkPort,
	}
	for name, check := range checks {
		if got := reflect.ValueOf(check).Pointer(); got != want {
			t.Errorf("%s checkPort pointer = %x, want checkHTTPPortFree pointer %x", name, got, want)
		}
	}
}
