// Pure rendering logic for the refresh-unit command. Kept free of build
// tags so the unit-file contract (User/ExecStart preservation, section
// placement) is testable on every development platform; the Linux-only
// side effects (reading /etc, daemon-reload) live in refresh_unit_linux.go.
package app

import (
	"strings"
)

// systemBinaryUnitPath is the installed binary path as it must appear in a
// systemd ExecStart line: always a forward-slash Linux path, independent of the
// build platform's separator. filepath.Join would yield backslashes on a Windows
// test runner and corrupt the unit contract.
func systemBinaryUnitPath() string { return systemBinaryDir + "/" + systemBinaryName }

// refreshedUnit renders the unit refresh-unit writes over the installed
// one. It is the packaged hardened unit with the ExecStart reconciled against
// what is already on disk, by four rules in order:
//
//   - User=/Group= are preserved: a legacy root install stays root
//     instead of being switched to a possibly missing senhub user
//     (217/USER crash loop, #575).
//   - An ExecStart pointing at the pre-0.5.4 managed binary is repointed at the
//     system binary EVEN THOUGH that file still exists (#794). This is the one
//     case where an existing binary is not respected, and it needs saying: the
//     old path is not somewhere an operator chose, it is a layout we shipped and
//     are migrating off. Without this rule every upgraded host would keep
//     running the service-user-owned copy forever and the migration would
//     silently never happen — refresh-unit's own preservation rule would see to
//     that.
//   - Any other non-canonical ExecStart whose binary still exists is preserved
//     verbatim (with its WorkingDirectory=): CLI installs render their
//     own ExecStart (custom binary path, --config-path, flags) and a
//     refresh must not silently repoint them at the packaging path
//     (#396).
//   - A non-canonical ExecStart whose binary is gone (e.g. an installer
//     invoked from /tmp, #576) is repointed at the system binary while keeping
//     its arguments, so refresh-unit remains the documented repair for a
//     203/EXEC unit.
//
// binaryExists abstracts the filesystem check so the decision logic is
// unit-testable.
func refreshedUnit(installed string, binaryExists func(string) bool) string {
	// Preservation wraps EVERY outcome. It used to sit on the last return
	// only, so the most common host of all — one whose ExecStart already
	// matches the packaged line — took an early return and lost the
	// operator's directives anyway (#826).
	return withPreservedDirectives(refreshedUnitBody(installed, binaryExists), installed)
}

// refreshedUnitBody applies the four ExecStart rules described above.
func refreshedUnitBody(installed string, binaryExists func(string) bool) string {
	unit := canonicalUnitForUser(installedServiceUser(installed))

	execLine, workDir := installedExecStart(installed)
	canonicalExec := packagedExecStartLine()
	if execLine == "" || execLine == canonicalExec {
		return unit
	}

	binPath, args := splitExecStartLine(execLine)
	switch {
	case unescapeSystemdPath(binPath) == legacyManagedBinaryPath():
		if args == "" {
			return unit
		}
		execLine = "ExecStart=" + systemBinaryUnitPath() + " " + args
		workDir = ""
	case !binaryExists(unescapeSystemdPath(binPath)):
		if args == "" {
			return unit
		}
		execLine = "ExecStart=" + systemBinaryUnitPath() + " " + args
		workDir = ""
	}

	lines := strings.Split(unit, "\n")
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		if strings.HasPrefix(line, "ExecStart=") {
			out = append(out, execLine)
			if workDir != "" {
				out = append(out, workDir)
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// retiredUnitDirectives are directives an earlier packaged unit set and the
// current one leaves out on purpose. Found in an installed unit they are our
// own old default, not an operator's addition, and preserving them would put
// the retired setting straight back: MemoryDenyWriteExecute=true, removed
// because the IBM i probe's JVM and native runner cannot start under it,
// came back on every refreshed unit. ProtectClock=true, set up to 0.6.3,
// filters adjtimex, so a refreshed unit that kept it never let the cpu probe
// read clock synchronisation again.
var retiredUnitDirectives = []string{"MemoryDenyWriteExecute", "ProtectClock"}

func managedDirectiveKeys(rendered string) map[string]bool {
	managed := serviceDirectiveKeys(rendered)
	// Keys the refresh decides on its own, including by deliberately
	// omitting them: a root unit carries no User=, and an ExecStart with
	// no WorkingDirectory means the refresh dropped it on purpose.
	// Preserving those would undo the rules above.
	for _, decided := range []string{"ExecStart", "WorkingDirectory", "User", "Group"} {
		managed[decided] = true
	}
	for _, retired := range retiredUnitDirectives {
		managed[retired] = true
	}
	// Without this key the filter of the installed unit is carried over as
	// an operator's directive instead of staying omitted on old systemd.
	if omitsSyscallFilter(rendered) {
		managed["SystemCallFilter"] = true
	}
	return managed
}

// withPreservedDirectives carries operator-added [Service] directives from
// the installed unit over to the refreshed one.
//
// The refreshed unit is rendered from the packaged template, so anything an
// operator had added inline was silently dropped: a host carrying
// EnvironmentFile= inline (rather than in a drop-in) lost its credentials on
// refresh, and the agent then came back up with its OTLP output rejected at
// config validation while the rest kept working — a quiet outage nobody saw
// for 24 minutes (#826).
//
// Only keys the template does NOT define are carried over: directives we
// manage (hardening, ExecStart, User=) are the point of the refresh and must
// win. Drop-ins are unaffected, they were never part of this file.
func withPreservedDirectives(refreshed, installed string) string {
	managed := managedDirectiveKeys(refreshed)
	var extra []string
	for _, line := range serviceSectionLines(installed) {
		key, ok := directiveKey(line)
		if !ok || managed[key] {
			continue
		}
		extra = append(extra, line)
	}
	if len(extra) == 0 {
		return refreshed
	}

	lines := strings.Split(refreshed, "\n")
	out := make([]string, 0, len(lines)+len(extra)+2)
	inserted := false
	for _, line := range lines {
		// Close the [Service] section with the preserved lines, before the
		// next section header (typically [Install]).
		if !inserted && strings.HasPrefix(strings.TrimSpace(line), "[") &&
			strings.TrimSpace(line) != "[Service]" && len(out) > 0 {
			out = append(out, preservedDirectivesComment)
			out = append(out, extra...)
			out = append(out, "")
			inserted = true
		}
		out = append(out, line)
	}
	if !inserted {
		out = append(out, preservedDirectivesComment)
		out = append(out, extra...)
	}
	return strings.Join(out, "\n")
}

// serviceSectionLines returns the directive lines of the [Service] section.
func serviceSectionLines(unit string) []string {
	var lines []string
	inService := false
	for _, line := range strings.Split(unit, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inService = trimmed == "[Service]"
			continue
		}
		if inService && trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

// serviceDirectiveKeys is the set of directive keys the [Service] section
// of a unit defines.
func serviceDirectiveKeys(unit string) map[string]bool {
	keys := map[string]bool{}
	for _, line := range serviceSectionLines(unit) {
		if key, ok := directiveKey(line); ok {
			keys[key] = true
		}
	}
	return keys
}

// directiveKey splits "Key=value" into its key. Reports false for a line
// that is not a directive.
func directiveKey(line string) (string, bool) {
	idx := strings.Index(line, "=")
	if idx <= 0 {
		return "", false
	}
	return strings.TrimSpace(line[:idx]), true
}

// installedServiceUser reads the User= directive from the installed unit
// and returns the user the refreshed unit must keep running as. A unit
// with no User= (or User=root) is a legacy root install: refreshing it
// must NOT switch it to the senhub user, because that user may not exist
// and the root-owned binary in /usr/local/bin cannot be re-staged by a
// unit rewrite alone (#575). Anything else is preserved verbatim.
func installedServiceUser(unit string) string {
	for _, line := range strings.Split(unit, "\n") {
		trimmed := strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(trimmed, "User="); ok {
			user := strings.TrimSpace(v)
			if user == "" {
				return rootServiceUser
			}
			return user
		}
	}
	return rootServiceUser
}

// canonicalUnitForUser returns the packaged hardened unit with its
// User=/Group= directives set to the given service user. For the default
// senhub user this is packagedSystemdUnit unchanged; for a root install
// it yields the same hardened directives but User=root/Group=root, so a
// legacy root agent keeps starting after a refresh.
func canonicalUnitForUser(serviceUser string) string {
	if serviceUser == rootServiceUser {
		return canonicalRootUnit()
	}
	if serviceUser == defaultServiceUser {
		return packagedSystemdUnit
	}
	lines := strings.Split(packagedSystemdUnit, "\n")
	out := make([]string, len(lines))
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "User="):
			out[i] = "User=" + serviceUser
		case strings.HasPrefix(line, "Group="):
			out[i] = "Group=" + serviceUser
		default:
			out[i] = line
		}
	}
	return strings.Join(out, "\n")
}

// canonicalRootUnit renders rootSystemdScript — the very template
// `install --user root` hands to kardianos/service — as a concrete unit
// file, so a refresh produces what the install produced instead of a
// second, disagreeing "canonical root unit" (#689).
//
// Refreshing a root install used to yield the hardened template with
// User=root, which carries CapabilityBoundingSet=/AmbientCapabilities=
// (all capabilities dropped). A refresh therefore stripped a --user root
// install of the capabilities that are the whole reason to choose it —
// raw ICMP sockets, privileged ports — and did it silently, since the
// unit still started.
//
// Only two lines of the template are not literal unit syntax: ExecStart
// carries kardianos placeholders, replaced here by the packaged
// ExecStart so refreshedUnit can splice the installed one over it as it
// does for every other user; and the {{if}}-wrapped WorkingDirectory,
// dropped for the same reason (refreshedUnit re-inserts the installed
// one alongside a non-canonical ExecStart).
func canonicalRootUnit() string {
	lines := strings.Split(rootSystemdScript, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "ExecStart="):
			out = append(out, packagedExecStartLine())
		case strings.HasPrefix(line, "{{if .WorkingDirectory}}"):
			continue
		default:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// installedExecStart returns the first ExecStart= and WorkingDirectory=
// lines of the installed unit (trimmed, prefix included), empty when
// absent.
func installedExecStart(unit string) (execStart, workingDirectory string) {
	for _, line := range strings.Split(unit, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ExecStart=") && execStart == "" {
			execStart = trimmed
		}
		if strings.HasPrefix(trimmed, "WorkingDirectory=") && workingDirectory == "" {
			workingDirectory = trimmed
		}
	}
	return execStart, workingDirectory
}

// packagedExecStartLine returns the ExecStart= line of the packaged unit.
func packagedExecStartLine() string {
	for _, line := range strings.Split(packagedSystemdUnit, "\n") {
		if strings.HasPrefix(line, "ExecStart=") {
			// TrimSpace so a CRLF-checked-out unit (Windows runner) matches
			// installedExecStart, which trims each line — otherwise the stray
			// \r makes a canonical unit look non-canonical.
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// splitExecStartLine splits an ExecStart= line into the binary path (its
// first token) and the remaining argument string.
func splitExecStartLine(line string) (binPath, args string) {
	cmd := strings.TrimPrefix(line, "ExecStart=")
	binPath, args, _ = strings.Cut(strings.TrimSpace(cmd), " ")
	return binPath, strings.TrimSpace(args)
}

// unescapeSystemdPath reverses the \x20 space escaping
// kardianos/service's cmdEscape applies to the ExecStart binary path, so
// the existence check sees the real filesystem path.
func unescapeSystemdPath(path string) string {
	return strings.ReplaceAll(path, `\x20`, " ")
}

// diffLines returns a slice of display lines representing the diff between
// old and new. Each line is prefixed with "  " (unchanged), "- " (removed),
// or "+ " (added). The algorithm is a simple O(n) prefix/suffix trim + block
// diff, adequate for the ~50-line unit files this command handles.
func diffLines(old, new string) []string {
	oldLines := strings.Split(old, "\n")
	newLines := strings.Split(new, "\n")

	// Find the common prefix length.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}

	// Find the common suffix length (not overlapping the prefix).
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	// The differing regions.
	oldMid := oldLines[prefix : len(oldLines)-suffix]
	newMid := newLines[prefix : len(newLines)-suffix]

	if len(oldMid) == 0 && len(newMid) == 0 {
		return nil
	}

	var out []string
	// Leading context (up to 3 lines).
	ctxStart := prefix - 3
	if ctxStart < 0 {
		ctxStart = 0
	}
	for _, l := range oldLines[ctxStart:prefix] {
		out = append(out, "  "+l)
	}
	for _, l := range oldMid {
		out = append(out, "- "+l)
	}
	for _, l := range newMid {
		out = append(out, "+ "+l)
	}
	// Trailing context (up to 3 lines).
	ctxEnd := len(oldLines) - suffix + 3
	if ctxEnd > len(oldLines) {
		ctxEnd = len(oldLines)
	}
	for _, l := range oldLines[len(oldLines)-suffix : ctxEnd] {
		out = append(out, "  "+l)
	}
	return out
}
