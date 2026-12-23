package spec

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

var (
	networkPathDriveRE         = regexp.MustCompile(`(?s)^[a-z]:/.*$`)
	networkPathPipeRE          = regexp.MustCompile(`^pipe/[^/]+$`)
	networkPathPhysicalDriveRE = regexp.MustCompile(`^physicaldrive[0-9]+$`)
	networkPathVolumeRE        = regexp.MustCompile(`(?s)^volume\{[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}(/.*)?$`)
)

// NetworkPath finds network paths because opening one on Windows sends the service account's
// credentials to the server it names, so callers must not treat such a path as local.
func NetworkPath(params []ParamSpec, managed map[string]any, known ...map[string]any) string {
	candidates := make([]any, len(known))
	for i := range known {
		candidates[i] = known[i]
	}
	return walkNetworkPath(ParamSpec{Fields: params}, "", managed, candidates)
}

func walkNetworkPath(param ParamSpec, path string, value any, candidates []any) string {
	if param.FreeText || (param.Secret && !param.NamesHostFile()) {
		return ""
	}

	v := indirectNetworkPathValue(value)
	if !v.IsValid() {
		return ""
	}

	if s, ok := networkPathStringValue(v); ok {
		for _, candidate := range candidates {
			if candidateString, ok := networkPathString(candidate); ok && s == candidateString {
				return ""
			}
		}

		if param.CommaList {
			knownItems := make(map[string]struct{})
			for _, candidate := range candidates {
				candidateString, ok := networkPathString(candidate)
				if !ok {
					continue
				}
				for _, item := range strings.Split(candidateString, ",") {
					knownItems[strings.TrimSpace(item)] = struct{}{}
				}
			}
			for _, item := range strings.Split(s, ",") {
				item = strings.TrimSpace(item)
				if _, ok := knownItems[item]; ok {
					continue
				}
				if isManagedNetworkPath(item) {
					return path
				}
			}
			return ""
		}

		if isManagedNetworkPath(s) {
			return path
		}
		return ""
	}

	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		itemCandidates := networkPathListCandidates(candidates)
		for i := 0; i < v.Len(); i++ {
			item := networkPathValueInterface(v.Index(i))
			if networkPathEqualToAny(item, itemCandidates) {
				continue
			}
			if found := walkNetworkPath(param, path, item, itemCandidates); found != "" {
				return found
			}
		}

	case reflect.Map:
		type sortableKey struct {
			printed string
			tie     string
			value   reflect.Value
		}

		keys := make([]sortableKey, 0, v.Len())
		for _, keyValue := range v.MapKeys() {
			key := networkPathValueInterface(keyValue)
			keys = append(keys, sortableKey{
				printed: fmt.Sprint(key),
				tie:     fmt.Sprintf("%T:%#v", key, key),
				value:   keyValue,
			})
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].printed == keys[j].printed {
				return keys[i].tie < keys[j].tie
			}
			return keys[i].printed < keys[j].printed
		})

		for _, key := range keys {
			field, ok := ParamNamed(param.Fields, key.printed)
			if !ok {
				field = ParamSpec{Key: key.printed}
			}

			childPath := key.printed
			if path != "" {
				childPath = path + "." + key.printed
			}

			found := walkNetworkPath(
				field,
				childPath,
				networkPathValueInterface(v.MapIndex(key.value)),
				networkPathMapCandidates(candidates, key.printed),
			)
			if found != "" {
				return found
			}
		}
	}

	return ""
}

// SealedNetworkPath checks opened secrets for the same reason: opening a network path on
// Windows sends the service account's credentials to the server it names.
func SealedNetworkPath(params []ParamSpec, path, value string) bool {
	if path == "" {
		return false
	}

	segments := strings.Split(path, ".")
	fields := params
	var param ParamSpec
	known := true

	for _, segment := range segments {
		found, ok := ParamNamed(fields, segment)
		if !ok {
			known = false
			break
		}
		param = found
		fields = found.Fields
	}

	if !known {
		param = ParamSpec{Key: segments[len(segments)-1]}
	}
	return param.NamesHostFile() && isManagedNetworkPath(value)
}

func isManagedNetworkPath(s string) bool {
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\uFEFF'
	})
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, `\`, "/")

	for _, prefix := range []string{"smb:", "cifs:", "nfs:", "afp:", "dav:", "davs:"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}

	if strings.HasPrefix(s, "file:") {
		return networkPathFileValue(s[len("file:"):])
	}

	if strings.HasPrefix(s, "/??/") {
		return true
	}

	if strings.HasPrefix(s, "//?/") || strings.HasPrefix(s, "//./") {
		prefix := s[:4]
		rest := s[4:]
		allowed := false

		switch prefix {
		case "//?/":
			allowed = networkPathDriveRE.MatchString(rest) || networkPathVolumeRE.MatchString(rest)
		case "//./":
			allowed = networkPathDriveRE.MatchString(rest) ||
				networkPathPipeRE.MatchString(rest) ||
				networkPathPhysicalDriveRE.MatchString(rest)
		}

		if !allowed {
			return true
		}
		return networkPathDeviceHasParentSegment(rest)
	}

	if strings.HasPrefix(s, "//") {
		return true
	}
	return false
}

func networkPathFileValue(rest string) bool {
	authority := ""
	path := rest

	if strings.HasPrefix(rest, "//") {
		remainder := rest[2:]
		authorityEnd := strings.IndexByte(remainder, '/')
		if authorityEnd < 0 {
			authority = remainder
			path = ""
		} else {
			authority = remainder[:authorityEnd]
			path = remainder[authorityEnd:]
		}
	}

	var err error
	authority, err = url.PathUnescape(authority)
	if err != nil {
		return true
	}
	path, err = url.PathUnescape(path)
	if err != nil {
		return true
	}

	authority = strings.ReplaceAll(authority, `\`, "/")
	path = strings.ReplaceAll(path, `\`, "/")

	if authority != "" && authority != "localhost" {
		return true
	}
	return strings.HasPrefix(path, "//") || strings.HasPrefix(path, "/??/")
}

// Trailing dots and spaces can make a device-path segment climb back to its root.
func networkPathDeviceHasParentSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		dots := 0
		onlyDotsAndSpaces := true
		for _, r := range segment {
			switch r {
			case '.':
				dots++
			case ' ':
			default:
				onlyDotsAndSpaces = false
			}
		}
		if onlyDotsAndSpaces && dots >= 2 {
			return true
		}
	}
	return false
}

func indirectNetworkPathValue(value any) reflect.Value {
	var v reflect.Value
	if reflected, ok := value.(reflect.Value); ok {
		v = reflected
	} else {
		v = reflect.ValueOf(value)
	}

	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Ptr) {
		if v.IsNil() {
			return reflect.Value{}
		}
		v = v.Elem()
	}
	return v
}

func networkPathValueInterface(v reflect.Value) any {
	if !v.IsValid() || !v.CanInterface() {
		return nil
	}
	return v.Interface()
}

func networkPathStringValue(v reflect.Value) (string, bool) {
	v = indirectNetworkPathValue(v)
	if !v.IsValid() {
		return "", false
	}
	if v.Kind() == reflect.String {
		return v.String(), true
	}
	if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
		bytes := make([]byte, v.Len())
		for i := range bytes {
			bytes[i] = byte(v.Index(i).Uint())
		}
		return string(bytes), true
	}
	return "", false
}

func networkPathString(value any) (string, bool) {
	return networkPathStringValue(indirectNetworkPathValue(value))
}

func networkPathListCandidates(candidates []any) []any {
	var result []any
	for _, candidate := range candidates {
		v := indirectNetworkPathValue(candidate)
		if !v.IsValid() {
			continue
		}
		if s, ok := networkPathStringValue(v); ok {
			result = append(result, s)
			continue
		}
		if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
			continue
		}
		for i := 0; i < v.Len(); i++ {
			result = append(result, networkPathValueInterface(v.Index(i)))
		}
	}
	return result
}

func networkPathMapCandidates(candidates []any, key string) []any {
	var result []any
	for _, candidate := range candidates {
		v := indirectNetworkPathValue(candidate)
		if !v.IsValid() || v.Kind() != reflect.Map {
			continue
		}

		iter := v.MapRange()
		for iter.Next() {
			candidateKey := networkPathValueInterface(iter.Key())
			if fmt.Sprint(candidateKey) == key {
				result = append(result, networkPathValueInterface(iter.Value()))
			}
		}
	}
	return result
}

func networkPathEqualToAny(value any, candidates []any) bool {
	normalized := normalizeNetworkPathValue(value)
	for _, candidate := range candidates {
		if reflect.DeepEqual(normalized, normalizeNetworkPathValue(candidate)) {
			return true
		}
	}
	return false
}

func normalizeNetworkPathValue(value any) any {
	return normalizeNetworkPathReflectValue(indirectNetworkPathValue(value))
}

func normalizeNetworkPathReflectValue(v reflect.Value) any {
	v = indirectNetworkPathValue(v)
	if !v.IsValid() {
		return nil
	}
	if s, ok := networkPathStringValue(v); ok {
		return s
	}

	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		result := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			result[i] = normalizeNetworkPathReflectValue(v.Index(i))
		}
		return result

	case reflect.Map:
		result := make(map[string]any, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := fmt.Sprint(networkPathValueInterface(iter.Key()))
			result[key] = normalizeNetworkPathReflectValue(iter.Value())
		}
		return result

	default:
		return networkPathValueInterface(v)
	}
}
