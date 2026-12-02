//go:build linux

package hostsw

import (
	"context"
	"io"
	"os"
	"os/exec"
)

var rpmDBPaths = []string{"/var/lib/rpm", "/usr/lib/sysimage/rpm"}

// readInstalled reads every package database present on the host. It fails
// when a present database cannot be read whole; a host with none reads empty.
func readInstalled(ctx context.Context) ([]pkg, error) {
	distro := ""
	if f, err := os.Open("/etc/os-release"); err == nil {
		distro = parseOSReleaseID(f)
		f.Close()
	}

	var all []pkg

	if _, err := os.Stat("/var/lib/dpkg/status"); err == nil {
		f, err := os.Open("/var/lib/dpkg/status")
		if err != nil {
			return nil, err
		}
		pkgs, err := parseDpkgStatus(f, distro)
		f.Close()
		if err != nil {
			return nil, err
		}
		all = append(all, pkgs...)
	}

	if _, err := exec.LookPath("rpm"); err == nil {
		for _, p := range rpmDBPaths {
			if _, err := os.Stat(p); err != nil {
				continue
			}
			pkgs, err := readRPM(ctx, distro)
			if err != nil {
				return nil, err
			}
			all = append(all, pkgs...)
			break
		}
	}

	return all, nil
}

// unused guards against io being dropped if the file evolves.
var _ = io.Discard
