package app

import (
	"fmt"
	"strconv"
	"strings"
)

const syscallGroupMinSystemd = 239
const syscallFilterOmittedComment = "# No SystemCallFilter=: systemd older than 239 does not know @system-service."

func parseSystemdVersion(out string) (int, error) {
	firstLine, _, _ := strings.Cut(out, "\n")
	fields := strings.Fields(firstLine)
	if len(fields) < 2 || fields[0] != "systemd" {
		return 0, fmt.Errorf("cannot parse systemd version from %q", firstLine)
	}

	word := fields[1]
	end := 0
	for end < len(word) && word[end] >= '0' && word[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, fmt.Errorf("cannot parse systemd version from %q", firstLine)
	}
	version, err := strconv.Atoi(word[:end])
	if err != nil || version <= 0 {
		return 0, fmt.Errorf("cannot parse systemd version from %q", firstLine)
	}
	return version, nil
}

func unitForSystemd(unit string, version int) string {
	if version <= 0 || version >= syscallGroupMinSystemd {
		return unit
	}
	lines := strings.Split(unit, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "SystemCallFilter=") && strings.Contains(trimmed, "@system-service") {
			lines[i] = syscallFilterOmittedComment
		}
	}
	return strings.Join(lines, "\n")
}

func omitsSyscallFilter(unit string) bool {
	return strings.Contains(unit, syscallFilterOmittedComment)
}

func syscallFilterNotice(unit string) string {
	if !omitsSyscallFilter(unit) {
		return ""
	}
	return "systemd is older than 239: the unit is written without its system call filter, so this protection is absent."
}
