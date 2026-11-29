//go:build windows

package hostsw

import "context"

// readInstalled reads the Windows uninstall database and converts it to
// packages.
func readInstalled(ctx context.Context) ([]pkg, error) {
	entries, err := readUninstallEntries()
	if err != nil {
		return nil, err
	}
	return windowsPackages(entries), nil
}
