package logger

import "sync/atomic"

var valueMasker atomic.Pointer[func(string) string]

// SetValueMasker installs fn, applied to every string value of a JSON log
// record and to every non-JSON line before the credential redaction. nil
// removes it. Safe for concurrent use with logging.
func SetValueMasker(fn func(string) string) {
	if fn == nil {
		valueMasker.Store(nil)
		return
	}
	valueMasker.Store(&fn)
}

func applyValueMasker(s string) string {
	fn := valueMasker.Load()
	if fn == nil {
		return s
	}
	return (*fn)(s)
}
