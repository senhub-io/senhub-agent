package filetail

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileTail_UnterminatedLastLineIsNotAStall(t *testing.T) {
	file := filepath.Join(t.TempDir(), "probe.log")
	writeFile(t, file, backlog(40))
	p, logs := stallProbe(t, file)
	defer stopFileTail(t, p)

	before := tailStateOf(t, p, file)
	f, err := os.OpenFile(filepath.Clean(file), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`1{"result":"ok"}`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 10; i++ {
		p.scanAndTail()
		time.Sleep(150 * time.Millisecond)
	}
	if got := logs.count("tail does not follow its file"); got != 0 {
		t.Fatalf("unexpected stall warnings: %d", got)
	}
	if after := tailStateOf(t, p, file); after != before {
		t.Fatal("tail was restarted for unterminated growth")
	}

	appendLines(t, file, "", "second line")
	if got := waitEmitted(p, 2, 10*time.Second); got != 2 {
		t.Fatalf("emitted = %d, want 2", got)
	}
}

func TestTailDivergence_GrowthWithANewlineIsAStall(t *testing.T) {
	file := filepath.Join(t.TempDir(), "diverge.log")
	writeFile(t, file, backlog(40))
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	size := info.Size()
	ts := &tailState{opened: info, headFP: fingerprint(file, DefaultFingerprintLength), checkedOffset: size}
	ts.offset.Store(size)

	appendLines(t, file, "complete line")
	reason, resume := ts.divergence(file)
	if reason != "the file grew and the tail read nothing of it" || !resume {
		t.Fatalf("divergence = %q, %v", reason, resume)
	}
}

func TestTailDivergence_UnterminatedGrowthIsNotAStall(t *testing.T) {
	file := filepath.Join(t.TempDir(), "diverge.log")
	writeFile(t, file, backlog(40))
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	size := info.Size()
	ts := &tailState{opened: info, headFP: fingerprint(file, DefaultFingerprintLength), checkedOffset: size}
	ts.offset.Store(size)

	f, err := os.OpenFile(filepath.Clean(file), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("partial"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	reason, resume := ts.divergence(file)
	if reason != "" || resume {
		t.Fatalf("divergence = %q, %v; want no stall", reason, resume)
	}
}

func TestHoldsCompleteLine(t *testing.T) {
	dir := t.TempDir()

	noNewline := filepath.Join(dir, "no-newline.log")
	writeFile(t, noNewline, "abc")

	newline := filepath.Join(dir, "newline.log")
	writeFile(t, newline, "ab\ncd")

	before := filepath.Join(dir, "before.log")
	writeFile(t, before, "ab\ncd")

	large := make([]byte, maxUnterminatedScan+10)
	for i := range large {
		large[i] = 'x'
	}
	largeFile := filepath.Join(dir, "large.log")
	if err := os.WriteFile(largeFile, large, 0o600); err != nil {
		t.Fatal(err)
	}

	missing := filepath.Join(dir, "missing.log")

	cases := []struct {
		name string
		path string
		from int64
		to   int64
		want bool
	}{
		{"no newline in range", noNewline, 0, 3, false},
		{"newline inside range", newline, 0, 5, true},
		{"newline only before from", before, 3, 5, false},
		{"range larger than cap without newline", largeFile, 0, int64(len(large)), true},
		{"missing file", missing, 0, 10, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := holdsCompleteLine(tc.path, tc.from, tc.to); got != tc.want {
				t.Fatalf("holdsCompleteLine(%q, %d, %d) = %v, want %v", tc.path, tc.from, tc.to, got, tc.want)
			}
		})
	}
}
