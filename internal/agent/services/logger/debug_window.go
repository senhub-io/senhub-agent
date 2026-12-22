package logger

import (
	"sort"
	"strings"
)

type debugWindow struct {
	all      bool
	prefixes []string
}

var debugWindowExcluded = []string{"configuration", "opamp", "extension", "server"}

func SetDebugWindow(prefixes []string) {
	cleaned := make([]string, 0, len(prefixes))
	seen := make(map[string]struct{}, len(prefixes))
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		cleaned = append(cleaned, prefix)
	}
	sort.Strings(cleaned)

	window := &debugWindow{all: len(cleaned) == 0}
	if !window.all {
		window.prefixes = cleaned
	}
	mutateLevelState(func(st *levelState) {
		st.window = window
	})
}

func ClearDebugWindow() {
	mutateLevelState(func(st *levelState) {
		st.window = nil
	})
}

func DebugWindowExcludedModules() []string {
	return append([]string(nil), debugWindowExcluded...)
}

func debugWindowCovers(st *levelState, module string) bool {
	if st == nil || st.window == nil {
		return false
	}
	for _, prefix := range debugWindowExcluded {
		if prefixMatches(prefix, module) {
			return false
		}
	}
	if st.window.all {
		return true
	}
	for _, prefix := range st.window.prefixes {
		if prefixMatches(prefix, module) {
			return true
		}
	}
	return false
}

func prefixMatches(prefix, module string) bool {
	return module == prefix || strings.HasPrefix(module, prefix+".")
}
