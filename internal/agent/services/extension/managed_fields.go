package extension

import (
	"sort"
	"strings"
	"sync"
)

// ManagedFields says which fields of a probe a fleet server sets and which
// of them it leaves open to local settings. Field names are "enabled",
// "interval" and "params.<key>".
type ManagedFields struct {
	// Added is true for a probe the server created, which has no local
	// file; false for a local probe the server adopted.
	Added bool
	// Type is the probe type, for the console listing of added probes.
	Type string
	Set  []string
	Open []string
}

var (
	managedFieldsMu     sync.RWMutex
	managedFieldsSource func() map[string]ManagedFields
)

// SetManagedFieldsSource installs the function that reports the managed
// fields of every probe, keyed by probe name as configured. It returns a
// function restoring the previous source. nil uninstalls it.
func SetManagedFieldsSource(fn func() map[string]ManagedFields) (restore func()) {
	managedFieldsMu.Lock()
	prev := managedFieldsSource
	managedFieldsSource = fn
	managedFieldsMu.Unlock()
	return func() {
		managedFieldsMu.Lock()
		managedFieldsSource = prev
		managedFieldsMu.Unlock()
	}
}

// ManagedFieldsFor reports the managed fields of a probe, matching its
// name without regard to case. ok is false when no source is installed or
// the probe is not managed.
func ManagedFieldsFor(name string) (ManagedFields, bool) {
	managedFieldsMu.RLock()
	fn := managedFieldsSource
	managedFieldsMu.RUnlock()
	if fn == nil {
		return ManagedFields{}, false
	}
	all := fn()
	for key, mf := range all {
		if strings.EqualFold(key, name) {
			return mf, true
		}
	}
	return ManagedFields{}, false
}

// AllManagedFields returns every managed probe, or nil without a source.
func AllManagedFields() map[string]ManagedFields {
	managedFieldsMu.RLock()
	fn := managedFieldsSource
	managedFieldsMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn()
}

// Locked reports whether field is set by the server and not open.
func (m ManagedFields) Locked(field string) bool {
	open := false
	for _, f := range m.Open {
		if f == field {
			open = true
			break
		}
	}
	if open {
		return false
	}
	for _, f := range m.Set {
		if f == field {
			return true
		}
	}
	return false
}

// sortedKeys returns the keys of a set map in a stable order. It is a
// helper for callers wanting deterministic iteration over field sets.
func sortedKeys(set []string) []string {
	keys := append([]string(nil), set...)
	sort.Strings(keys)
	return keys
}
