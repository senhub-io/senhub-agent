package aixstat

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

const errptTimeLayout = "0102150406"

var errptSummaryPattern = regexp.MustCompile(`^([0-9A-Fa-f]{8})\s+([0-9]{10})\s+([A-Za-z])\s+([HSOU])\s+(\S+)(\s+(.*))?$`)

// ErrptSummaryLine is one line of the errpt summary listing.
type ErrptSummaryLine struct {
	Identifier   string
	Time         time.Time
	RawTime      string
	Type         string
	Class        string
	ResourceName string
	Description  string
}

// Key returns a stable digest used to count identical summary lines.
func (l ErrptSummaryLine) Key() string {
	joined := strings.Join([]string{
		l.Identifier,
		l.RawTime,
		l.Type,
		l.Class,
		l.ResourceName,
		l.Description,
	}, "\x1f")
	sum := sha256.Sum256([]byte(joined))
	return hex.EncodeToString(sum[:16])
}

// ParseErrptSummary parses the fixed-format errpt summary listing.
func ParseErrptSummary(out []byte, loc *time.Location) (lines []ErrptSummaryLine, parseErrors int) {
	for _, rawLine := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		fields := strings.Fields(rawLine)
		if len(fields) > 0 && fields[0] == "IDENTIFIER" {
			continue
		}

		match := errptSummaryPattern.FindStringSubmatch(rawLine)
		if match == nil {
			parseErrors++
			continue
		}

		parsedTime, err := time.ParseInLocation(errptTimeLayout, match[2], loc)
		if err != nil {
			parseErrors++
			continue
		}

		lines = append(lines, ErrptSummaryLine{
			Identifier:   match[1],
			Time:         parsedTime,
			RawTime:      match[2],
			Type:         match[3],
			Class:        match[4],
			ResourceName: match[5],
			Description:  strings.TrimSpace(match[7]),
		})
	}
	return lines, parseErrors
}

// ErrptTypeName maps an errpt type letter to its type word.
func ErrptTypeName(letter string) string {
	switch letter {
	case "P":
		return "PERM"
	case "T":
		return "TEMP"
	case "I":
		return "INFO"
	case "U":
		return "UNKN"
	default:
		return letter
	}
}

// ErrptStartArg formats t as the start value expected by errpt -s.
func ErrptStartArg(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(errptTimeLayout)
}
