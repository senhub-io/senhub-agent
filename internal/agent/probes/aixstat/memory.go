package aixstat

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseCountList parses the "<number> <label>" lines of `vmstat -s` and `vmstat -v`: the first field is
// the value (float), the rest of the line joined by single spaces is the key (e.g.
// "total address trans. faults", "cpu context switches", "memory pages", "numperm percentage").
// Lines whose first field does not parse are skipped. Returns an error when nothing parsed.
func ParseCountList(out []byte) (map[string]float64, error) {
	values := make(map[string]float64)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		values[strings.Join(fields[1:], " ")] = value
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("parse count list: no numeric values found")
	}
	return values, nil
}

// PageSize is the 4 KB frame AIX counts memory in when no unit is given.
const PageSize = 4096

// Svmon is the global report of `svmon -G -O unit=KB` (or plain `svmon -G`), in bytes.
type Svmon struct {
	Size, Inuse, Free, Pin, Virtual uint64 // the "memory" row
	Available                       uint64 // the "available" column of the memory row; HasAvailable false when the column is absent
	HasAvailable                    bool
	PgSpaceSize, PgSpaceInuse       uint64 // the "pg space" row (two values)
	Work, Pers, Clnt                uint64 // the "in use" row, columns work, pers, clnt
}

// ParseSvmonG parses `svmon -G`. When a line "Unit: KB" (or MB, GB) precedes the table, values are in
// that unit (1024, 1048576, 1073741824 bytes); with no Unit line they are 4 KB frames (PageSize).
// Any other unit (e.g. "auto") is an error. The "memory" row is read against the header line just above
// it (fields "size inuse free pin virtual [available] mmode"), by header name, not by position; the
// trailing "mmode" value (e.g. "Ded") is text and ignored. The "pg space" row has two values (size,
// inuse). The "in use" row is read against the header "work pers clnt other" just above the "pin" row
// (the "in use" row has only 3 values: work, pers, clnt). Stops before the "PageSize" table.
// Returns an error when the memory row is missing.
func ParseSvmonG(out []byte) (Svmon, error) {
	var report Svmon
	multiplier := uint64(PageSize)
	var memoryHeader []string
	var inUseHeader []string
	memorySeen := false

	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "PageSize" {
			break
		}
		if fields[0] == "Unit:" {
			if len(fields) < 2 {
				return Svmon{}, fmt.Errorf("parse svmon -G: missing unit value")
			}
			var err error
			multiplier, err = svmonUnitMultiplier(fields[1])
			if err != nil {
				return Svmon{}, fmt.Errorf("parse svmon -G: %w", err)
			}
			continue
		}
		if fields[0] == "size" && len(fields) > 1 && fields[1] == "inuse" {
			memoryHeader = fields
			continue
		}
		if fields[0] == "work" && len(fields) >= 3 && fields[1] == "pers" && fields[2] == "clnt" {
			inUseHeader = fields
			continue
		}

		switch {
		case fields[0] == "memory" && len(memoryHeader) > 0:
			memorySeen = true
			for i, name := range memoryHeader {
				if i+1 >= len(fields) {
					break
				}
				if name == "mmode" {
					continue
				}
				value, ok := parseSvmonValue(fields[i+1], multiplier)
				if !ok {
					continue
				}
				switch name {
				case "size":
					report.Size = value
				case "inuse":
					report.Inuse = value
				case "free":
					report.Free = value
				case "pin":
					report.Pin = value
				case "virtual":
					report.Virtual = value
				case "available":
					report.Available = value
					report.HasAvailable = true
				}
			}

		case len(fields) >= 2 && fields[0] == "pg" && fields[1] == "space":
			if len(fields) > 2 {
				if value, ok := parseSvmonValue(fields[2], multiplier); ok {
					report.PgSpaceSize = value
				}
			}
			if len(fields) > 3 {
				if value, ok := parseSvmonValue(fields[3], multiplier); ok {
					report.PgSpaceInuse = value
				}
			}

		case len(fields) >= 2 && fields[0] == "in" && fields[1] == "use":
			for i, name := range inUseHeader {
				if i+2 >= len(fields) {
					break
				}
				value, ok := parseSvmonValue(fields[i+2], multiplier)
				if !ok {
					continue
				}
				switch name {
				case "work":
					report.Work = value
				case "pers":
					report.Pers = value
				case "clnt":
					report.Clnt = value
				}
			}
		}
	}

	if !memorySeen || report.Size == 0 {
		return Svmon{}, fmt.Errorf("parse svmon -G: memory row not found or without a size")
	}
	return report, nil
}

func svmonUnitMultiplier(unit string) (uint64, error) {
	switch strings.ToUpper(unit) {
	case "KB":
		return 1024, nil
	case "MB":
		return 1048576, nil
	case "GB":
		return 1073741824, nil
	default:
		return 0, fmt.Errorf("unsupported unit %q", unit)
	}
}

func parseSvmonValue(field string, multiplier uint64) (uint64, bool) {
	value, err := strconv.ParseUint(field, 10, 64)
	if err != nil {
		return 0, false
	}
	if value > ^uint64(0)/multiplier {
		return 0, false
	}
	return value * multiplier, true
}

// PagingSpace is `lsps -s`: total paging space and the percentage used.
type PagingSpace struct {
	TotalBytes  uint64
	UsedPercent float64
}

// ParseLspsS parses `lsps -s`: a header "Total Paging Space   Percent Used" then a line like
// "8192MB   2%" (sizes may be KB, MB, GB, TB suffixed; 1024-based). Error when the values line is missing.
func ParseLspsS(out []byte) (PagingSpace, error) {
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "Total" {
			continue
		}

		total, err := parseLspsSize(fields[0])
		if err != nil {
			continue
		}
		percent, err := strconv.ParseFloat(strings.TrimSuffix(fields[1], "%"), 64)
		if err != nil || math.IsNaN(percent) || math.IsInf(percent, 0) {
			continue
		}
		return PagingSpace{TotalBytes: total, UsedPercent: percent}, nil
	}
	return PagingSpace{}, fmt.Errorf("parse lsps -s: values line not found")
}

func parseLspsSize(field string) (uint64, error) {
	if len(field) <= 2 {
		return 0, fmt.Errorf("invalid size %q: missing number or unit", field)
	}

	var multiplier float64
	switch strings.ToUpper(field[len(field)-2:]) {
	case "KB":
		multiplier = 1024
	case "MB":
		multiplier = 1048576
	case "GB":
		multiplier = 1073741824
	case "TB":
		multiplier = 1099511627776
	default:
		return 0, fmt.Errorf("invalid size %q: unsupported unit", field)
	}

	value, err := strconv.ParseFloat(field[:len(field)-2], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q: %w", field, err)
	}
	bytes := value * multiplier
	if value < 0 || math.IsNaN(bytes) || math.IsInf(bytes, 0) || bytes < 0 || bytes >= float64(^uint64(0)) {
		return 0, fmt.Errorf("invalid size %q: value out of range", field)
	}
	return uint64(bytes), nil
}
