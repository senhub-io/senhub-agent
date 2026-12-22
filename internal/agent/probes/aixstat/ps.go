package aixstat

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PsArgs are the arguments the process probe passes to ps; ParsePs expects this column order.
func PsArgs() []string {
	return []string{"-e", "-o", "pid,user,pcpu,rssize,vsz,thcount,etime,comm"}
}

// Process is one row of ps.
type Process struct {
	PID        int32
	User       string
	CPUPercent float64 // %CPU as ps prints it (CPU time over the process lifetime)
	RSSBytes   uint64  // rssize (KB) * 1024
	VSZBytes   uint64  // vsz (KB) * 1024
	Threads    int32
	Elapsed    time.Duration // etime
	Command    string        // comm; the remaining fields joined by one space
}

// ParsePs parses the output of `ps` run with PsArgs(): a header line (skipped: any line whose first
// field does not parse as an integer), then rows of 8+ fields in the order of PsArgs. A row with a
// field that does not parse is skipped.
func ParsePs(out []byte) []Process {
	var processes []Process
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 8 {
			continue
		}

		pid, err := strconv.ParseInt(fields[0], 10, 32)
		if err != nil {
			continue
		}
		cpu, err := strconv.ParseFloat(fields[2], 64)
		if err != nil {
			continue
		}
		rssKB, err := strconv.ParseUint(fields[3], 10, 64)
		if err != nil {
			continue
		}
		vszKB, err := strconv.ParseUint(fields[4], 10, 64)
		if err != nil {
			continue
		}
		threads, err := strconv.ParseInt(fields[5], 10, 32)
		if err != nil {
			continue
		}
		elapsed, err := ParseEtime(fields[6])
		if err != nil {
			continue
		}

		processes = append(processes, Process{
			PID:        int32(pid),
			User:       fields[1],
			CPUPercent: cpu,
			RSSBytes:   rssKB * 1024,
			VSZBytes:   vszKB * 1024,
			Threads:    int32(threads),
			Elapsed:    elapsed,
			Command:    strings.Join(fields[7:], " "),
		})
	}
	return processes
}

// ParseEtime parses the ps etime format "[[dd-]hh:]mm:ss" ("23-04:11:52", "02:03:17", "45:09", "00:05").
func ParseEtime(s string) (time.Duration, error) {
	original := s
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, fmt.Errorf("parse etime %q: expected [[dd-]hh:]mm:ss", original)
	}

	var days, hours, minutes, seconds uint64
	var err error
	if len(parts) == 3 {
		hourField := parts[0]
		if dayField, hourValue, found := strings.Cut(hourField, "-"); found {
			days, err = strconv.ParseUint(dayField, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("parse etime %q days: %w", original, err)
			}
			hourField = hourValue
		}
		hours, err = strconv.ParseUint(hourField, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("parse etime %q hours: %w", original, err)
		}
		minutes, err = strconv.ParseUint(parts[1], 10, 64)
	} else {
		minutes, err = strconv.ParseUint(parts[0], 10, 64)
	}
	if err != nil {
		return 0, fmt.Errorf("parse etime %q minutes: %w", original, err)
	}

	seconds, err = strconv.ParseUint(parts[len(parts)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse etime %q seconds: %w", original, err)
	}
	if minutes >= 60 || seconds >= 60 {
		return 0, fmt.Errorf("parse etime %q: minutes and seconds must be below 60", original)
	}
	if len(parts) == 3 && strings.Contains(parts[0], "-") && hours >= 24 {
		return 0, fmt.Errorf("parse etime %q: hours must be below 24 when days are present", original)
	}

	const maxDuration = time.Duration(1<<63 - 1)
	total := time.Duration(0)
	for _, value := range []struct {
		n    uint64
		unit time.Duration
	}{
		{days, 24 * time.Hour},
		{hours, time.Hour},
		{minutes, time.Minute},
		{seconds, time.Second},
	} {
		if value.n > uint64((maxDuration-total)/value.unit) { // #nosec G115 - total never exceeds maxDuration, so the quotient is not negative
			return 0, fmt.Errorf("parse etime %q: duration overflows time.Duration", original)
		}
		total += time.Duration(value.n) * value.unit // #nosec G115 - bounded by the check above
	}
	return total, nil
}

// CountProcesses counts the data rows of a ps output that has one header line (non-blank lines minus one,
// never negative).
func CountProcesses(out []byte) int {
	lines := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines == 0 {
		return 0
	}
	return lines - 1
}
