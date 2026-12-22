package aixstat

import (
	"fmt"
	"strconv"
	"strings"
)

// Lparstat is one `lparstat <interval> 1` sample.
type Lparstat struct {
	Type  string  // "shared" or "dedicated"
	Mode  string  // "capped", "uncapped" or "donating"
	SMT   int     // smt=
	LCPU  int     // lcpu=
	MemMB float64 // mem= without the "MB" suffix

	PoolSize    float64 // psize=
	HasPoolSize bool

	Entitlement    float64 // ent=; absent on dedicated partitions
	HasEntitlement bool

	// Columns maps statistics headers to values by position. Unparseable and "-" values are absent.
	Columns map[string]float64
}

// ParseLparstat parses `lparstat <interval> 1`.
func ParseLparstat(out []byte) (Lparstat, error) {
	stats := Lparstat{Columns: make(map[string]float64)}
	lines := outputLines(out)

	configuration := -1
	for i, line := range lines {
		if strings.Contains(line, "System configuration:") {
			configuration = i
			break
		}
	}
	if configuration < 0 {
		return stats, fmt.Errorf("parse lparstat: System configuration line missing")
	}

	for _, field := range strings.Fields(lines[configuration]) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch key {
		case "type":
			stats.Type = strings.ToLower(value)
		case "mode":
			stats.Mode = strings.ToLower(value)
		case "smt":
			if number, err := strconv.Atoi(value); err == nil {
				stats.SMT = number
			}
		case "lcpu":
			if number, err := strconv.Atoi(value); err == nil {
				stats.LCPU = number
			}
		case "mem":
			if number, ok := parseMBValue(value); ok {
				stats.MemMB = number
			}
		case "psize":
			if number, err := strconv.ParseFloat(value, 64); err == nil {
				stats.PoolSize = number
				stats.HasPoolSize = true
			}
		case "ent":
			if number, err := strconv.ParseFloat(value, 64); err == nil {
				stats.Entitlement = number
				stats.HasEntitlement = true
			}
		}
	}

	header := -1
	for i := configuration + 1; i < len(lines); i++ {
		fields := strings.Fields(lines[i])
		if len(fields) > 0 && strings.HasPrefix(fields[0], "%user") {
			header = i
			break
		}
	}
	if header < 0 {
		return stats, fmt.Errorf("parse lparstat: statistics values line missing")
	}

	lineIndex := header + 1
	for lineIndex < len(lines) && strings.TrimSpace(lines[lineIndex]) == "" {
		lineIndex++
	}
	if lineIndex < len(lines) && isDashes(lines[lineIndex], 1) {
		lineIndex++
	}
	for lineIndex < len(lines) && strings.TrimSpace(lines[lineIndex]) == "" {
		lineIndex++
	}
	if lineIndex >= len(lines) {
		return stats, fmt.Errorf("parse lparstat: statistics values line missing")
	}

	headers := strings.Fields(lines[header])
	values := strings.Fields(lines[lineIndex])
	if len(values) == 0 || isDashes(lines[lineIndex], 1) {
		return stats, fmt.Errorf("parse lparstat: statistics values line missing")
	}
	for i, name := range headers {
		if i >= len(values) || values[i] == "-" {
			continue
		}
		value, err := strconv.ParseFloat(values[i], 64)
		if err != nil {
			continue
		}
		stats.Columns[name] = value
	}
	return stats, nil
}

// LparInfo is the static configuration `lparstat -i` prints.
type LparInfo struct {
	PartitionName   string
	PartitionNumber int
	Type            string // for example "Shared-SMT-4" or "Dedicated-SMT-8"
	Mode            string // for example "Uncapped"

	EntitledCapacity    float64
	HasEntitledCapacity bool

	OnlineVirtualCPUs    int
	HasOnlineVirtualCPUs bool

	OnlineMemoryMB    float64
	HasOnlineMemoryMB bool

	// Fields holds every key/value line, including values which have no typed representation.
	Fields map[string]string
}

// ParseLparstatInfo parses `lparstat -i`, splitting each field on its first colon because values may
// themselves contain colons.
func ParseLparstatInfo(out []byte) (LparInfo, error) {
	info := LparInfo{Fields: make(map[string]string)}
	for _, line := range outputLines(out) {
		key, value, ok := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			continue
		}
		info.Fields[key] = strings.TrimSpace(value)
	}
	if len(info.Fields) == 0 {
		return info, fmt.Errorf("parse lparstat -i: no key/value lines found")
	}

	info.PartitionName = infoString(info.Fields, "Partition Name")
	info.Type = infoString(info.Fields, "Type")
	info.Mode = infoString(info.Fields, "Mode")

	if value := info.Fields["Partition Number"]; value != "-" {
		if number, err := strconv.Atoi(value); err == nil {
			info.PartitionNumber = number
		}
	}
	if value := info.Fields["Entitled Capacity"]; value != "-" {
		if number, err := strconv.ParseFloat(value, 64); err == nil {
			info.EntitledCapacity = number
			info.HasEntitledCapacity = true
		}
	}
	if value := info.Fields["Online Virtual CPUs"]; value != "-" {
		if number, err := strconv.Atoi(value); err == nil {
			info.OnlineVirtualCPUs = number
			info.HasOnlineVirtualCPUs = true
		}
	}
	if value := info.Fields["Online Memory"]; value != "-" {
		if number, ok := parseMBValue(value); ok {
			info.OnlineMemoryMB = number
			info.HasOnlineMemoryMB = true
		}
	}
	return info, nil
}

func infoString(fields map[string]string, key string) string {
	value := fields[key]
	if value == "-" {
		return ""
	}
	return value
}

func parseMBValue(value string) (float64, bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return 0, false
	}
	number := fields[0]
	if len(number) >= 2 && strings.EqualFold(number[len(number)-2:], "MB") {
		number = number[:len(number)-2]
	} else if len(fields) > 1 && !strings.EqualFold(fields[1], "MB") {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}
