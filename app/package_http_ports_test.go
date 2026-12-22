package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPackageScriptsKnowTheDefaultPorts(t *testing.T) {
	script, err := os.ReadFile("../packaging/nfpm/scripts/preinstall.sh")
	if err != nil {
		t.Fatal(err)
	}

	var ports []string
	for port := defaultHTTPPort; port <= lastDefaultHTTPPort; port++ {
		ports = append(ports, fmt.Sprintf("%d", port))
	}
	wantLoop := "for port in " + strings.Join(ports, " ") + "; do"
	if !strings.Contains(string(script), wantLoop) {
		t.Errorf("preinstall.sh does not contain %q", wantLoop)
	}

	config, err := os.ReadFile("../packaging/nfpm/conf/strategies.d/00-http.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("  port: %d", defaultHTTPPort),
		fmt.Sprintf("  bind_address: %q", defaultHTTPBindAddress),
	} {
		if !strings.Contains(string(config), want) {
			t.Errorf("00-http.yaml does not contain %q", want)
		}
	}
}

func TestPreinstallReadsTheListeners(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not found")
	}

	data, err := os.ReadFile("../packaging/nfpm/scripts/preinstall.sh")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	start, end := -1, -1
	for i, line := range lines {
		if start == -1 {
			if strings.HasPrefix(line, "every_http_port_taken") && strings.Contains(line, "{") {
				start = i
			}
			continue
		}
		if line == "}" {
			end = i
			break
		}
	}
	if start == -1 || end == -1 {
		t.Fatal("every_http_port_taken function not found")
	}
	function := strings.Join(lines[start:end+1], "\n")

	var ports []int
	for port := defaultHTTPPort; port <= lastDefaultHTTPPort; port++ {
		ports = append(ports, port)
	}
	procLines := func(address, state string, ports []int) string {
		var b strings.Builder
		for i, port := range ports {
			b.WriteString(fmt.Sprintf("   %d: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000     0        0 1 1\n", i, address, port, state))
		}
		return b.String()
	}

	loopback := procLines("0100007F", "0A", ports)
	anyIPv4 := procLines("00000000", "0A", ports)
	anyIPv6 := procLines(strings.Repeat("0", 32), "0A", ports)
	half := len(ports) / 2

	tests := []struct {
		name        string
		four        string
		six         string
		fourMissing bool
		sixMissing  bool
		want        bool
	}{
		{name: "loopback", four: loopback, want: true},
		{name: "any IPv4", four: anyIPv4, want: true},
		{name: "any IPv6", six: anyIPv6, want: true},
		{name: "nine of ten", four: procLines("0100007F", "0A", ports[:len(ports)-1]), want: false},
		{name: "other address", four: procLines("0200000A", "0A", ports), want: false},
		{name: "wrong state", four: procLines("0100007F", "06", ports), want: false},
		{name: "four missing", fourMissing: true, want: false},
		{name: "half in four half in six", four: procLines("0100007F", "0A", ports[:half]), six: procLines(strings.Repeat("0", 32), "0A", ports[half:]), want: true},
		{name: "six missing with ten in four", four: loopback, sixMissing: true, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			six := filepath.Join(dir, "six")
			four := filepath.Join(dir, "four")

			script := strings.ReplaceAll(function, "/proc/net/tcp6", six)
			script = strings.ReplaceAll(script, "/proc/net/tcp", four)
			script += "\nevery_http_port_taken\n"

			if !tc.fourMissing {
				if err := os.WriteFile(four, []byte(tc.four), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.sixMissing {
				if err := os.WriteFile(six, []byte(tc.six), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			output, err := exec.Command("sh", "-eu", "-c", script).CombinedOutput() // #nosec G204 - runs the packaged script's own function
			got := err == nil
			if got != tc.want {
				t.Errorf("every_http_port_taken taken = %v, want %v (err: %v, output: %s)", got, tc.want, err, output)
			}
		})
	}
}
