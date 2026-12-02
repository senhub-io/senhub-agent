//go:build !windows

package hostsw

import (
	"context"
	"os/exec"
)

// execCommandContext runs a command with the given context.
func execCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
