package app

import (
	"strings"
	"testing"
)

func TestParseSystemdVersion(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		want    int
		wantErr bool
	}{
		{name: "features on following lines", out: "systemd 237\n+PAM +AUDIT", want: 237},
		{name: "package release", out: "systemd 239 (239-82.el8)", want: 239},
		{name: "debian release", out: "systemd 252 (252.39-1~deb12u1)", want: 252},
		{name: "ubuntu release", out: "systemd 255.4-1ubuntu8", want: 255},
		{name: "empty", out: "", wantErr: true},
		{name: "missing version", out: "systemd", wantErr: true},
		{name: "nonnumeric version", out: "systemd abc", wantErr: true},
		{name: "wrong program", out: "systemctl 237", wantErr: true},
		{name: "zero", out: "systemd 0", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSystemdVersion(tt.out)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseSystemdVersion(%q) = %d, want an error", tt.out, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSystemdVersion(%q): %v", tt.out, err)
			}
			if got != tt.want {
				t.Fatalf("parseSystemdVersion(%q) = %d, want %d", tt.out, got, tt.want)
			}
		})
	}
}

func TestUnitForSystemdKeepsTheUnitFrom239(t *testing.T) {
	if !strings.Contains(packagedSystemdUnit, "\nSystemCallFilter=@system-service adjtimex") {
		t.Fatal("packagedSystemdUnit does not contain the expected system call filter")
	}

	for _, version := range []int{239, 252, 0, -1} {
		for _, user := range []string{"senhub", "root", "monitor"} {
			units := []struct {
				name string
				unit string
			}{
				{name: "linux script", unit: linuxSystemdScript(user)},
				{name: "canonical unit", unit: canonicalUnitForUser(user)},
				{name: "desired unit", unit: desiredFor(t, user)},
			}
			for _, tc := range units {
				if got := unitForSystemd(tc.unit, version); got != tc.unit {
					t.Errorf("%s changed for user %q at systemd version %d", tc.name, user, version)
				}
			}
		}
	}
}

func TestUnitForSystemdOmitsTheFilterBefore239(t *testing.T) {
	for _, version := range []int{219, 234, 237, 238} {
		got := unitForSystemd(packagedSystemdUnit, version)
		if versionTestHasFilterLine(got) {
			t.Errorf("version %d: got a SystemCallFilter line:\n%s", version, got)
		}
		if count := strings.Count(got, syscallFilterOmittedComment); count != 1 {
			t.Errorf("version %d: omission comment occurs %d times, want once", version, count)
		}

		wantLines := strings.Split(packagedSystemdUnit, "\n")
		gotLines := strings.Split(got, "\n")
		if len(gotLines) != len(wantLines) {
			t.Fatalf("version %d: got %d lines, want %d", version, len(gotLines), len(wantLines))
		}
		replaced := 0
		for i, line := range wantLines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "SystemCallFilter=") && strings.Contains(trimmed, "@system-service") {
				replaced++
				if gotLines[i] != syscallFilterOmittedComment {
					t.Errorf("version %d: line %d = %q, want omission comment", version, i+1, gotLines[i])
				}
				continue
			}
			if gotLines[i] != line {
				t.Errorf("version %d: unrelated line %d changed from %q to %q", version, i+1, line, gotLines[i])
			}
		}
		if replaced == 0 {
			t.Errorf("version %d: packaged unit had no filter to replace", version)
		}
		if !strings.Contains(got, "SystemCallErrorNumber=EPERM") {
			t.Errorf("version %d: SystemCallErrorNumber=EPERM was removed", version)
		}
		notice := syscallFilterNotice(got)
		if notice == "" || !strings.Contains(notice, "239") {
			t.Errorf("version %d: notice = %q, want a nonempty notice containing 239", version, notice)
		}
	}
}

func TestUnitForSystemdKeepsAnotherFilter(t *testing.T) {
	unit := "[Service]\nSystemCallFilter=~@mount\n"
	got := unitForSystemd(unit, 237)
	if got != unit {
		t.Fatalf("unit changed:\n got: %q\nwant: %q", got, unit)
	}
	if notice := syscallFilterNotice(got); notice != "" {
		t.Fatalf("got notice %q for an unrelated filter", notice)
	}
}

func TestRefreshRemovesTheFilterOnceOnOldSystemd(t *testing.T) {
	const operatorLine = "EnvironmentFile=/etc/senhub-agent/env"
	installed := strings.Replace(packagedSystemdUnit, "[Install]", operatorLine+"\n[Install]", 1)
	if installed == packagedSystemdUnit {
		t.Fatal("could not add the operator line before [Install]")
	}

	first := unitForSystemd(refreshedUnit(installed, binaryAlways(true)), 237)
	if versionTestHasFilterLine(first) {
		t.Fatalf("first refresh retained a SystemCallFilter line:\n%s", first)
	}
	if !strings.Contains(first, operatorLine) {
		t.Fatalf("first refresh removed the operator line:\n%s", first)
	}

	second := unitForSystemd(refreshedUnit(first, binaryAlways(true)), 237)
	if second != first {
		t.Fatalf("second refresh changed the unit:\nfirst:\n%s\nsecond:\n%s", first, second)
	}

	restored := unitForSystemd(refreshedUnit(first, binaryAlways(true)), 239)
	if !versionTestHasFilterLine(restored) {
		t.Fatalf("unit refreshed for systemd 239 has no SystemCallFilter line:\n%s", restored)
	}
	if strings.Contains(restored, syscallFilterOmittedComment) {
		t.Fatalf("unit refreshed for systemd 239 retains the omission comment:\n%s", restored)
	}
}

func TestReconcileRemovesTheFilterOnOldSystemd(t *testing.T) {
	desired := unitForSystemd(desiredFor(t, defaultServiceUser), 237)
	host := &fakeUnitHost{unit: desiredFor(t, defaultServiceUser), enabled: true}

	_, err := reconcileInstalledService(host.ops(), desired)
	if err != nil {
		t.Fatalf("first reconcile failed: %v", err)
	}
	if host.writes != 1 {
		t.Fatalf("first reconcile performed %d writes, want 1", host.writes)
	}
	if versionTestHasFilterLine(host.unit) {
		t.Fatalf("reconciled unit retains a SystemCallFilter line:\n%s", host.unit)
	}

	unitAfterFirst := host.unit
	writesAfterFirst := host.writes
	_, err = reconcileInstalledService(host.ops(), desired)
	if err != nil {
		t.Fatalf("second reconcile failed: %v", err)
	}
	if host.writes != writesAfterFirst {
		t.Fatalf("second reconcile changed writes from %d to %d", writesAfterFirst, host.writes)
	}
	if host.unit != unitAfterFirst {
		t.Fatalf("second reconcile changed the unit:\nfirst:\n%s\nsecond:\n%s", unitAfterFirst, host.unit)
	}
}

func versionTestHasFilterLine(unit string) bool {
	for _, line := range strings.Split(unit, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "SystemCallFilter=") {
			return true
		}
	}
	return false
}
