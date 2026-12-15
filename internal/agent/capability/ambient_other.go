//go:build !linux

package capability

// ClearAmbient does nothing: ambient capabilities exist only on Linux.
func ClearAmbient() error { return nil }
