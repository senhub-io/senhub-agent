//go:build !linux && !windows

package hostsw

import "context"

// readInstalled is unsupported on platforms other than Linux and Windows.
func readInstalled(ctx context.Context) ([]pkg, error) {
	return nil, errUnsupported
}
