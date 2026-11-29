package hostsw

import (
	"bufio"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// parseDpkgStatus reads the /var/lib/dpkg/status format: paragraphs separated
// by an empty line, "Key: value" fields, continuation lines starting with a
// space. The read succeeds only if the whole database was parsed.
func parseDpkgStatus(r io.Reader, distro string) ([]pkg, error) {
	scanner := bufio.NewScanner(r)
	byID := make(map[string]pkg)
	var order []string

	fields := make(map[string]string)
	curKey := ""

	flush := func() error {
		defer func() {
			fields = make(map[string]string)
			curKey = ""
		}()
		if len(fields) == 0 {
			return nil
		}
		if fields["Status"] != "install ok installed" {
			return nil
		}
		name := fields["Package"]
		if name == "" {
			return fmt.Errorf("dpkg status: installed entry without %s", "Package")
		}
		arch := fields["Architecture"]
		if arch == "" {
			return fmt.Errorf("dpkg status: installed entry without %s", "Architecture")
		}
		p := pkg{
			Type:    "deb",
			ID:      name + ":" + arch,
			Name:    name,
			Version: fields["Version"],
			Arch:    arch,
			Vendor:  fields["Origin"],
		}
		if distro != "" {
			p.PURL = fmt.Sprintf("pkg:deb/%s/%s@%s?arch=%s",
				distro, name, url.PathEscape(p.Version), arch)
		}
		if _, seen := byID[p.ID]; !seen {
			order = append(order, p.ID)
		}
		// A duplicate ID keeps the last occurrence.
		byID[p.ID] = p
		return nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return nil, err
			}
		case strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t"):
			if curKey != "" {
				fields[curKey] += "\n" + strings.TrimSpace(line)
			}
		default:
			i := strings.Index(line, ":")
			if i < 0 {
				continue
			}
			curKey = line[:i]
			fields[curKey] = strings.TrimSpace(line[i+1:])
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading dpkg status: %w", err)
	}
	if err := flush(); err != nil {
		return nil, err
	}

	pkgs := make([]pkg, 0, len(order))
	for _, id := range order {
		pkgs = append(pkgs, byID[id])
	}
	return pkgs, nil
}
