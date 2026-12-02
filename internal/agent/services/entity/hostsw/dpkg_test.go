package hostsw

import (
	"errors"
	"strings"
	"testing"
)

const dpkgStatusSample = `Package: libdemo1
Status: install ok installed
Architecture: amd64
Version: 1.2.3
Origin: Example Vendor
Description: Demo library
 This is a continuation line
 describing the package.

Package: demo-tools
Status: deinstall ok config-files
Architecture: amd64
Version: 0.1.0
Description: Removed but config kept.

Package: demo-tools
Status: install ok installed
Architecture: all
Version: 2.0-1
Origin: Example Vendor
Description: Demo tools.
`

func TestParseDpkgStatus(t *testing.T) {
	pkgs, err := parseDpkgStatus(strings.NewReader(dpkgStatusSample), "debian")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pkgs) != 2 {
		t.Fatalf("got %d packages, want 2", len(pkgs))
	}
	p := pkgs[0]
	if p.Type != "deb" || p.ID != "libdemo1:amd64" || p.Name != "libdemo1" ||
		p.Version != "1.2.3" || p.Arch != "amd64" || p.Vendor != "Example Vendor" ||
		p.InstallTime != 0 {
		t.Fatalf("unexpected package: %+v", p)
	}
	if p.PURL != "pkg:deb/debian/libdemo1@1.2.3?arch=amd64" {
		t.Fatalf("unexpected purl: %q", p.PURL)
	}
	if pkgs[1].ID != "demo-tools:all" || pkgs[1].Version != "2.0-1" {
		t.Fatalf("unexpected package: %+v", pkgs[1])
	}
}

func TestParseDpkgStatusNoDistro(t *testing.T) {
	pkgs, err := parseDpkgStatus(strings.NewReader(dpkgStatusSample), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pkgs[0].PURL != "" {
		t.Fatalf("unexpected purl: %q", pkgs[0].PURL)
	}
}

func TestParseDpkgStatusMissingArchitecture(t *testing.T) {
	input := `Package: demo-tools
Status: install ok installed
Version: 1.0
`
	_, err := parseDpkgStatus(strings.NewReader(input), "debian")
	if err == nil || err.Error() != "dpkg status: installed entry without Architecture" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseDpkgStatusMissingPackage(t *testing.T) {
	input := `Status: install ok installed
Architecture: amd64
Version: 1.0
`
	_, err := parseDpkgStatus(strings.NewReader(input), "debian")
	if err == nil || err.Error() != "dpkg status: installed entry without Package" {
		t.Fatalf("unexpected error: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestParseDpkgStatusReadError(t *testing.T) {
	_, err := parseDpkgStatus(errReader{}, "debian")
	if err == nil || !strings.Contains(err.Error(), "reading dpkg status") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseDpkgStatusDuplicateID(t *testing.T) {
	input := `Package: libdemo1
Status: install ok installed
Architecture: amd64
Version: 1.0

Package: libdemo1
Status: install ok installed
Architecture: amd64
Version: 1.1
`
	pkgs, err := parseDpkgStatus(strings.NewReader(input), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].Version != "1.1" {
		t.Fatalf("unexpected packages: %+v", pkgs)
	}
}
