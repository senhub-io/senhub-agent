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
	Time               time.Time // "Date/Time:" parsed in the location given to the parser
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

// ParseErrpt parses `errpt -a` output to discover candidate entries. A separator
// is a boundary only when the next non-blank line starts with "LABEL:"; free-form
// sections can therefore still contain forged candidates that must be verified.
func ParseErrpt(out []byte, loc *time.Location) []ErrptEntry {
	if loc == nil {
		loc = time.UTC
	}

	lines := strings.Split(string(out), "\n")
	parser := errptLineParser{loc: loc}
	var entries []ErrptEntry

	flush := func() {
		if parser.inEntry && parser.hasSequence {
			entries = append(entries, parser.entry)
		}
		parser.reset()
	}

	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if isErrptSeparator(line) {
			if errptBoundaryFollows(lines, i+1) {
				flush()
			}
			continue
		}
		parser.parseLine(line)
	}

	flush()
	return entries
}

// ParseErrptFirst parses only the first entry, with an optional leading separator.
// Detail Data is free text writable by local users and can contain forged separators
// and headers, so it terminates the trusted portion. Parsing also stops at a separator
// after the entry starts or at a second LABEL line. VPD contents are ignored up to
// the blank line that ends them, since VPD can precede Description.
func ParseErrptFirst(out []byte, loc *time.Location) (ErrptEntry, bool) {
	if loc == nil {
		loc = time.UTC
	}

	parser := errptLineParser{loc: loc}
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if isErrptSeparator(line) {
			if parser.inEntry {
				break
			}
			continue
		}
		if parser.inEntry && strings.HasPrefix(line, "LABEL:") {
			break
		}
		if line == "Detail Data" {
			break
		}
		parser.parseLine(line)
	}

	return parser.entry, parser.hasSequence
}

// ErrptStartArg formats t (in loc) as the mmddHHMMyy value `errpt -s` expects.
func ErrptStartArg(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format("0102150406")
}

type errptLineParser struct {
	loc         *time.Location
	entry       ErrptEntry
	section     string
	inEntry     bool
	hasSequence bool
	inDetail    bool
	inVPD       bool
	// headerDone is set by the first section title: errpt prints every
	// header field before the sections, so a "Key: value" line found later
	// is section text and must not overwrite the entry's identity.
	headerDone bool
}

func (p *errptLineParser) reset() {
	p.entry = ErrptEntry{}
	p.section = ""
	p.inEntry = false
	p.hasSequence = false
	p.inDetail = false
	p.inVPD = false
	p.headerDone = false
}

func (p *errptLineParser) parseLine(line string) {
	if line == "" {
		p.section = ""
		p.inVPD = false
		return
	}
	if p.inDetail || p.inVPD {
		return
	}
	if p.section != "" {
		appendErrptSectionLine(&p.entry, p.section, line)
		return
	}
	if isErrptSectionTitle(line) {
		p.inEntry = true
		p.headerDone = true
		switch line {
		case "Detail Data":
			p.inDetail = true
		case "VPD:":
			p.inVPD = true
		default:
			p.section = line
		}
		return
	}

	key, value, ok := strings.Cut(line, ":")
	if !ok || p.headerDone {
		return
	}
	key = strings.TrimSpace(key)
	value = strings.TrimSpace(value)

	switch key {
	case "LABEL":
		p.entry.Label = value
	case "IDENTIFIER":
		p.entry.Identifier = value
	case "Date/Time":
		value = strings.Join(strings.Fields(value), " ")
		p.entry.RawTime = value
		p.entry.Time = time.Time{}
		if parsed, err := time.ParseInLocation("Mon Jan 2 15:04:05 MST 2006", value, p.loc); err == nil {
			p.entry.Time = parsed
		}
	case "Sequence Number":
		p.entry.Sequence = 0
		p.hasSequence = false
		if sequence, err := strconv.ParseUint(value, 10, 64); err == nil {
			p.entry.Sequence = sequence
			p.hasSequence = true
		}
	case "Machine Id":
		p.entry.MachineID = value
	case "Node Id":
		p.entry.NodeID = value
	case "Class":
		p.entry.Class = value
	case "Type":
		p.entry.Type = value
	case "WPAR":
		p.entry.WPAR = value
	case "Resource Name":
		p.entry.ResourceName = value
	case "Resource Class":
		p.entry.ResourceClass = value
	case "Resource Type":
		p.entry.ResourceType = value
	case "Location":
		p.entry.Location = value
	default:
		return
	}
	p.inEntry = true
}

func errptBoundaryFollows(lines []string, next int) bool {
	for ; next < len(lines); next++ {
		line := strings.TrimSpace(lines[next])
		if line == "" {
			continue
		}
		return strings.HasPrefix(line, "LABEL:")
	}
	return false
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
