package logger

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const textLog = `2024-01-02 03:04:05.000 DBG debug message
2024-01-02 03:04:05.001 INF info message key=value
2024-01-02 03:04:05.002 WRN warn message
2024-01-02 03:04:05.003 ERR error message
`

func TestTailText(t *testing.T) {
	path := writeFile(t, textLog)
	got, err := TailFile(path, false, 10, zerolog.DebugLevel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d lines, want 4: %q", len(got), got)
	}
}

func TestTailTextLevelFilter(t *testing.T) {
	path := writeFile(t, textLog)
	got, err := TailFile(path, false, 10, zerolog.WarnLevel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "2024-01-02 03:04:05.002 WRN warn message" {
		t.Fatalf("got %q", got)
	}
}

func TestTailJSONLevelFilter(t *testing.T) {
	content := `{"level":"debug","message":"a"}
{"level":"info","message":"b"}
{"level":"error","message":"c"}
`
	path := writeFile(t, content)
	got, err := TailFile(path, true, 10, zerolog.ErrorLevel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != `{"level":"error","message":"c"}` {
		t.Fatalf("got %q", got)
	}
}

func TestTailLinesBound(t *testing.T) {
	path := writeFile(t, textLog)
	got, err := TailFile(path, false, 2, zerolog.DebugLevel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "2024-01-02 03:04:05.002 WRN warn message" {
		t.Fatalf("got %q", got)
	}
}

func TestTailWindowDropsPartialLine(t *testing.T) {
	content := "first line\nsecond line\nthird line\n"
	path := writeFile(t, content)
	// A window starting inside "second line\n" keeps only whole lines
	// after the partial one.
	got, err := tailFileWindow(path, false, 10, zerolog.DebugLevel, int64(len("ond line\nthird line\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "third line" {
		t.Fatalf("got %q", got)
	}
}

func TestTailMissingFile(t *testing.T) {
	_, err := TailFile(filepath.Join(t.TempDir(), "none.log"), false, 10, zerolog.DebugLevel)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v, want an error wrapping os.ErrNotExist", err)
	}
}

func TestTailWithNoLinesAskedReturnsNothing(t *testing.T) {
	path := writeFile(t, textLog)
	for _, n := range []int{0, -1} {
		got, err := TailFile(path, false, n, zerolog.DebugLevel)
		if err != nil || len(got) != 0 {
			t.Errorf("TailFile(lines=%d) = %q, %v; want nothing", n, got, err)
		}
	}
}

func TestTailKeepsTheOtherLinesAroundAVeryLongOne(t *testing.T) {
	long := "2024-01-02 03:04:05.000 WRN " + strings.Repeat("x", 1100*1024)
	path := writeFile(t, long+"\n2024-01-02 03:04:05.001 ERR after\n")
	got, err := TailFile(path, false, 10, zerolog.WarnLevel)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1] != "2024-01-02 03:04:05.001 ERR after" {
		t.Fatalf("got %d lines, want the long one and the one after", len(got))
	}
}
