package logger

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog"
)

// tailWindow bounds how much of the end of the file is read: the log
// rotates, and a diagnostic report never needs more than this.
const tailWindow = 2 << 20

type logFileInfo struct {
	path string
	json bool
}

var activeLogFile atomic.Pointer[logFileInfo]

// setActiveLogFile records the file the production logger writes to and
// its format, so LogTail can read what the process actually wrote.
func setActiveLogFile(path string, jsonFormat bool) {
	activeLogFile.Store(&logFileInfo{path: path, json: jsonFormat})
}

// ActiveLogFile returns the path and format of the file being written,
// and false when this process keeps no log file (console only).
func ActiveLogFile() (path string, json bool, ok bool) {
	if info := activeLogFile.Load(); info != nil {
		return info.path, info.json, true
	}
	return "", false, false
}

// TailFile returns the last lines of a log file whose level is at
// least min, in file order. The file was masked when written, so the
// lines are returned as they are.
func TailFile(path string, jsonFormat bool, lines int, min zerolog.Level) ([]string, error) {
	return tailFileWindow(path, jsonFormat, lines, min, tailWindow)
}

func tailFileWindow(path string, jsonFormat bool, lines int, min zerolog.Level, window int64) ([]string, error) {
	if lines <= 0 {
		return nil, nil
	}
	f, err := os.Open(path) //nolint:gosec // G304: the path is the logger's own file, never a caller's choice
	if err != nil {
		return nil, fmt.Errorf("opening the log file: %w", err)
	}
	defer f.Close()

	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("sizing the log file: %w", err)
	}
	readFrom := int64(0)
	if size > window {
		readFrom = size - window
	}
	if _, err := f.Seek(readFrom, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seeking the log file: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, window))
	if err != nil {
		return nil, fmt.Errorf("reading the log file: %w", err)
	}
	text := string(data)
	if readFrom > 0 {
		// The read may have started mid-line: drop the partial first line.
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		} else {
			text = ""
		}
	}

	var kept []string
	// The window bounds the text already: splitting it needs no line limit.
	for _, line := range strings.Split(text, "\n") {
		if line != "" && lineMatches(line, jsonFormat, min) {
			kept = append(kept, line)
		}
	}
	if len(kept) > lines {
		kept = kept[len(kept)-lines:]
	}
	return kept, nil
}

var textLevels = map[string]zerolog.Level{
	"TRC": zerolog.TraceLevel,
	"DBG": zerolog.DebugLevel,
	"INF": zerolog.InfoLevel,
	"WRN": zerolog.WarnLevel,
	"ERR": zerolog.ErrorLevel,
	"FTL": zerolog.FatalLevel,
	"PNC": zerolog.PanicLevel,
}

var jsonLevels = map[string]zerolog.Level{
	"trace": zerolog.TraceLevel,
	"debug": zerolog.DebugLevel,
	"info":  zerolog.InfoLevel,
	"warn":  zerolog.WarnLevel,
	"error": zerolog.ErrorLevel,
	"fatal": zerolog.FatalLevel,
	"panic": zerolog.PanicLevel,
}

func lineMatches(line string, jsonFormat bool, min zerolog.Level) bool {
	level, ok := lineLevel(line, jsonFormat)
	if !ok {
		// A line whose level cannot be read is kept only when even
		// debug output is wanted: it may be a continuation of a record.
		return min <= zerolog.DebugLevel
	}
	return level >= min
}

func lineLevel(line string, jsonFormat bool) (zerolog.Level, bool) {
	if jsonFormat {
		var rec struct {
			Level string `json:"level"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return 0, false
		}
		lvl, ok := jsonLevels[rec.Level]
		return lvl, ok
	}
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return 0, false
	}
	lvl, ok := textLevels[fields[2]]
	return lvl, ok
}
