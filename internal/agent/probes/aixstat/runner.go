// Package aixstat reads the AIX facts the host probes need from the text output of the AIX
// commands (lparstat, vmstat, svmon, lsps, mount, iostat, ps, errpt).
package aixstat

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner runs a command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// DefaultTimeout bounds one command.
const DefaultTimeout = 30 * time.Second

// ExecRunner runs commands in the C locale so their numeric and date formats are stable.
func ExecRunner(timeout time.Duration) Runner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		limit := timeout
		if limit <= 0 {
			limit = DefaultTimeout
		}
		cmdCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()

		cmd := exec.CommandContext(cmdCtx, name, args...) // #nosec G204 - callers pass fixed AIX command names and arguments built by the probes
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		processEnv := os.Environ()
		env := make([]string, 0, len(processEnv)+2)
		for _, entry := range processEnv {
			if strings.HasPrefix(entry, "LANG=") || strings.HasPrefix(entry, "LC_ALL=") {
				continue
			}
			env = append(env, entry)
		}
		cmd.Env = append(env, "LANG=C", "LC_ALL=C")

		if err := cmd.Run(); err != nil {
			commandLine := strings.Join(append([]string{name}, args...), " ")
			message := strings.TrimSpace(stderr.String())
			if len(message) > 512 {
				message = strings.TrimSpace(message[:512])
			}
			if message != "" {
				return nil, fmt.Errorf("run %s: %w: %s", commandLine, err, message)
			}
			return nil, fmt.Errorf("run %s: %w", commandLine, err)
		}
		return stdout.Bytes(), nil
	}
}

func outputLines(out []byte) []string {
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.Split(text, "\n")
}

func isDashes(line string, minimum int) bool {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '-':
			count++
		case ' ', '\t':
		default:
			return false
		}
	}
	return count >= minimum
}
