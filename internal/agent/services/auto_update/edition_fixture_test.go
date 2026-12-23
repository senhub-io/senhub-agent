package auto_update

import "testing"

func init() {
	readArchiveBase = func(path string) (string, error) {
		base, err := archiveBaseOfBinary(path)
		if err != nil {
			// The fixtures of the other tests are random bytes; they stand for
			// the full edition. A test of the reader itself calls
			// archiveBaseOfBinary or restores it.
			return archiveFull, nil
		}
		return base, nil
	}
}

func withArchiveBaseReader(t *testing.T, read func(string) (string, error)) {
	t.Helper()
	old := readArchiveBase
	readArchiveBase = read
	t.Cleanup(func() { readArchiveBase = old })
}
