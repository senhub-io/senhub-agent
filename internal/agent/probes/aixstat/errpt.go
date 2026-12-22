package aixstat

import (
	"strconv"
	"strings"
	"time"
)

// ErrptEntry is one entry of `errpt -a`.
type ErrptEntry struct {
	Label              string
	Identifier         string
	Time               time.Time // "Date/Time:" parsed in the location given to ParseErrpt
	RawTime            string    // the "Date/Time:" value as printed
	Sequence           uint64
	MachineID          string
	NodeID             string
	Class              string // H, S, O or U
	Type               string // PERM, TEMP, PERF, PEND, INFO or UNKN
	WPAR               string
	ResourceName       string
	ResourceClass      string
	ResourceType       string
	Location           string
	Description        string   // the line(s) under "Description", joined by "; "
	ProbableCauses     []string // lines under "Probable Causes"
	UserCauses         []string // lines under "User Causes"
	InstallCauses      []string // lines under "Install Causes"
	FailureCauses      []string // lines under "Failure Causes"
	RecommendedActions []string // lines under "Recommended Actions"
}

// ParseErrpt parses `errpt -a` output. Entries are separated by lines made only of dashes (at least 10).
func ParseErrpt(out []byte, loc *time.Location) []ErrptEntry {
	if loc == nil {
		loc = time.UTC
	}

	var entries []ErrptEntry
	var entry ErrptEntry
	var section string
	inEntry := false
	hasSequence := false
	// Detail Data holds free-form dumps that may contain "Key: value"
	// lines, so nothing after it is read as a header field.
	inDetail := false

	flush := func() {
		if inEntry && hasSequence {
			entries = append(entries, entry)
		}
		entry = ErrptEntry{}
		section = ""
		inEntry = false
		hasSequence = false
		inDetail = false
	}

	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if isErrptSeparator(line) {
			flush()
			continue
		}
		// A LABEL line always opens an entry, even if a separator was lost.
		if strings.HasPrefix(line, "LABEL:") && inEntry {
			flush()
		}
		if line == "" || (inDetail && !strings.HasPrefix(line, "LABEL:")) {
			section = ""
			continue
		}

		if section != "" {
			appendErrptSectionLine(&entry, section, line)
			continue
		}
		if isErrptSectionTitle(line) {
			section = line
			inEntry = true
			inDetail = line == "Detail Data"
			continue
		}

		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		switch key {
		case "LABEL":
			entry.Label = value
		case "IDENTIFIER":
			entry.Identifier = value
		case "Date/Time":
			value = strings.Join(strings.Fields(value), " ")
			entry.RawTime = value
			entry.Time = time.Time{}
			if parsed, err := time.ParseInLocation("Mon Jan 2 15:04:05 MST 2006", value, loc); err == nil {
				entry.Time = parsed
			}
		case "Sequence Number":
			entry.Sequence = 0
			hasSequence = false
			if sequence, err := strconv.ParseUint(value, 10, 64); err == nil {
				entry.Sequence = sequence
				hasSequence = true
			}
		case "Machine Id":
			entry.MachineID = value
		case "Node Id":
			entry.NodeID = value
		case "Class":
			entry.Class = value
		case "Type":
			entry.Type = value
		case "WPAR":
			entry.WPAR = value
		case "Resource Name":
			entry.ResourceName = value
		case "Resource Class":
			entry.ResourceClass = value
		case "Resource Type":
			entry.ResourceType = value
		case "Location":
			entry.Location = value
		default:
			continue
		}
		inEntry = true
	}

	flush()
	return entries
}

// ErrptStartArg formats t (in loc) as the mmddHHMMyy value `errpt -s` expects.
func ErrptStartArg(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format("0102150406")
}

func isErrptSeparator(line string) bool {
	return len(line) >= 10 && strings.Trim(line, "-") == ""
}

func isErrptSectionTitle(line string) bool {
	switch line {
	case "Description", "Probable Causes", "User Causes", "Install Causes",
		"Failure Causes", "Recommended Actions", "Detail Data", "VPD:":
		return true
	default:
		return false
	}
}

func appendErrptSectionLine(entry *ErrptEntry, section, line string) {
	switch section {
	case "Description":
		if entry.Description != "" {
			entry.Description += "; "
		}
		entry.Description += line
	case "Probable Causes":
		entry.ProbableCauses = append(entry.ProbableCauses, line)
	case "User Causes":
		entry.UserCauses = append(entry.UserCauses, line)
	case "Install Causes":
		entry.InstallCauses = append(entry.InstallCauses, line)
	case "Failure Causes":
		entry.FailureCauses = append(entry.FailureCauses, line)
	case "Recommended Actions":
		entry.RecommendedActions = append(entry.RecommendedActions, line)
	}
}
