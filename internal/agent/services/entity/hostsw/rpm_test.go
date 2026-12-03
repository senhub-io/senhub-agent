package hostsw

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseRPMQuery(t *testing.T) {
	var out strings.Builder
	fmt.Fprintf(&out, "demo-tools\t0\t1.0\t3.el9\tx86_64\tExample Vendor\t1700000000\n")
	fmt.Fprintf(&out, "kernel\t0\t5.14\t1.el9\tx86_64\tExample Vendor\t1700000100\n")
	fmt.Fprintf(&out, "kernel\t0\t5.14\t2.el9\tx86_64\tExample Vendor\t1700000200\n")
	fmt.Fprintf(&out, "libdemo1\t2\t1.0\t3.el9\tx86_64\t(none)\t1700000300\n")
	fmt.Fprintf(&out, "\n")

	pkgs, err := parseRPMQuery([]byte(out.String()), "rhel")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pkgs) != 4 {
		t.Fatalf("got %d packages, want 4", len(pkgs))
	}

	demo := pkgs[0]
	if demo.Type != "rpm" || demo.ID != "demo-tools.x86_64" || demo.Name != "demo-tools" ||
		demo.Version != "1.0-3.el9" || demo.Arch != "x86_64" ||
		demo.Vendor != "Example Vendor" || demo.InstallTime != 1700000000 {
		t.Fatalf("unexpected package: %+v", demo)
	}
	if demo.PURL != "pkg:rpm/rhel/demo-tools@1.0-3.el9?arch=x86_64" {
		t.Fatalf("unexpected purl: %q", demo.PURL)
	}

	k1, k2 := pkgs[1], pkgs[2]
	if k1.ID == k2.ID {
		t.Fatalf("kernel IDs should differ: %q", k1.ID)
	}
	if k1.ID != "kernel-5.14-1.el9.x86_64" || k2.ID != "kernel-5.14-2.el9.x86_64" {
		t.Fatalf("unexpected kernel IDs: %q %q", k1.ID, k2.ID)
	}

	lib := pkgs[3]
	if lib.Version != "2:1.0-3.el9" {
		t.Fatalf("unexpected version: %q", lib.Version)
	}
	if lib.Vendor != "" {
		t.Fatalf("unexpected vendor: %q", lib.Vendor)
	}
	if lib.PURL != "pkg:rpm/rhel/libdemo1@1.0-3.el9?arch=x86_64&epoch=2" {
		t.Fatalf("unexpected purl: %q", lib.PURL)
	}
}

func TestParseRPMQueryMalformedLine(t *testing.T) {
	input := "demo-tools\t0\t1.0\t3.el9\tx86_64\tExample Vendor\n"
	_, err := parseRPMQuery([]byte(input), "rhel")
	if err == nil || err.Error() != "rpm query: malformed line 1" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseRPMQueryNoDistro(t *testing.T) {
	input := "demo-tools\t0\t1.0\t3.el9\tx86_64\tExample Vendor\t0\n"
	pkgs, err := parseRPMQuery([]byte(input), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pkgs[0].PURL != "" {
		t.Fatalf("unexpected purl: %q", pkgs[0].PURL)
	}
}
