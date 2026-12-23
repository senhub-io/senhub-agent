//go:build !linux

package app

// unitUpdateHooks is a no-op because there is no systemd unit outside Linux.
func unitUpdateHooks() (refresh func(newBinary string) (string, error), restore func() error) {
	return func(string) (string, error) { return "", nil }, func() error { return nil }
}
