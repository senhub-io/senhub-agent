package hostsw

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
)

// rpmQueryFormat is the --queryformat of the rpm query: one line per package,
// fields separated by a tab.
const rpmQueryFormat = "%{NAME}\t%{EPOCHNUM}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\t%{VENDOR}\t%{INSTALLTIME}\n"

// installOnlyPackages are installed in several versions side by side, so
// their identity is the full NEVRA (dnf installonlypkgs defaults).
var installOnlyPackages = map[string]bool{"kernel": true, "kernel-core": true, "kernel-modules": true, "kernel-modules-core": true, "kernel-modules-extra": true, "kernel-devel": true, "kernel-uek": true, "kernel-uek-core": true, "kernel-uek-modules": true, "kernel-rt": true, "kernel-rt-core": true, "kernel-rt-modules": true, "installonlypkg": true, "gpg-pubkey": true}

// parseRPMQuery parses the output of the rpm query. The read succeeds only
// if every line was well-formed.
func parseRPMQuery(out []byte, distro string) ([]pkg, error) {
	lines := strings.Split(string(out), "\n")
	var pkgs []pkg
	n := 0
	for _, line := range lines {
		if line == "" {
			continue
		}
		n++
		parts := strings.Split(line, "\t")
		if len(parts) != 7 {
			return nil, fmt.Errorf("rpm query: malformed line %d", n)
		}
		name := parts[0]
		epoch := parts[1]
		version := parts[2]
		release := parts[3]
		arch := parts[4]
		vendor := parts[5]
		installTime, _ := strconv.ParseInt(parts[6], 10, 64)

		if arch == "(none)" {
			arch = ""
		}
		if vendor == "(none)" {
			vendor = ""
		}

		fullVersion := version + "-" + release
		purlVersion := version + "-" + release
		epochPrefix := ""
		if epoch != "0" {
			epochPrefix = epoch + ":"
			fullVersion = epochPrefix + fullVersion
		}

		id := name + "." + arch
		if installOnlyPackages[name] {
			id = name + "-" + epochPrefix + version + "-" + release + "." + arch
		}

		p := pkg{
			Type:        "rpm",
			ID:          id,
			Name:        name,
			Version:     fullVersion,
			Arch:        arch,
			Vendor:      vendor,
			InstallTime: installTime,
		}
		if distro != "" && arch != "" {
			p.PURL = fmt.Sprintf("pkg:rpm/%s/%s@%s-%s?arch=%s", distro, name, version, release, arch)
			if epoch != "0" {
				p.PURL += "&epoch=" + epoch
			}
		}
		_ = purlVersion
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

// readRPM runs the rpm query and parses its output.
func readRPM(ctx context.Context, distro string) ([]pkg, error) {
	var stdout bytes.Buffer
	cmd := execCommandContext(ctx, "rpm", "-qa", "--queryformat", rpmQueryFormat)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("running rpm query: %w", err)
	}
	return parseRPMQuery(stdout.Bytes(), distro)
}
