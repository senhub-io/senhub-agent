package spec

import (
	"reflect"
	"regexp"
	"strings"
	"unicode"
)

// Ambient returns a pointer to v, for Probe.AmbientCredentials.
func Ambient(v bool) *bool {
	return &v
}

// UsesAmbientCredentials reports AmbientCredentials, true when unset.
func (s Probe) UsesAmbientCredentials() bool {
	return s.AmbientCredentials == nil || *s.AmbientCredentials
}

// Param returns the top-level parameter spec with that key.
func (s Probe) Param(key string) (ParamSpec, bool) {
	for _, param := range s.Params {
		if param.Key == key {
			return param, true
		}
	}
	return ParamSpec{}, false
}

// IsTarget reports whether the top-level key says where the probe connects:
// declared Destination, or recognised by IsTargetParam.
func (s Probe) IsTarget(key string) bool {
	if param, ok := s.Param(key); ok && param.Destination {
		return true
	}
	return IsTargetParam(key)
}

var filePathParamPattern = regexp.MustCompile(`(?i)(^|_)(file|files|path|cert|certs|certificate|ca|cacert|ca_cert|sslrootcert|sslcert|sslkey|kubeconfig|socket|socket_path|keyfile|key_file|keystore|truststore|wallet)$`)

// IsFilePathParam reports whether a key names a file or socket on the host
// (a certificate, a CA bundle, a key, a kubeconfig, a socket): such a value
// lets a remote definition read host files.
func IsFilePathParam(key string) bool {
	key = strings.ToLower(key)
	switch key {
	case "private_key", "ssh_key", "keytab", "identity_file", "key_path":
		return true
	}
	return filePathParamPattern.MatchString(key) ||
		strings.HasSuffix(key, "_file") ||
		strings.HasSuffix(key, "_keytab") ||
		strings.Contains(key, "cert")
}

// HasUNCPath reports whether v, or a value nested in any list or map inside it,
// names a network path or a file URL; both separators count as one, leading
// whitespace and byte order marks are ignored and schemes compare without case.
func HasUNCPath(v any) bool {
	return hasNetworkPath(reflect.ValueOf(v))
}

func hasNetworkPath(v reflect.Value) bool {
	if !v.IsValid() {
		return false
	}
	switch v.Kind() {
	case reflect.String:
		return isNetworkPath(v.String())
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return false
		}
		return hasNetworkPath(v.Elem())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return isNetworkPath(string(v.Bytes()))
		}
		for i := 0; i < v.Len(); i++ {
			if hasNetworkPath(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if hasNetworkPath(iter.Value()) {
				return true
			}
		}
	}
	return false
}

func isNetworkPath(s string) bool {
	s = strings.TrimLeftFunc(s, func(r rune) bool {
		return r == '\uFEFF' || unicode.IsSpace(r)
	})
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, `\`, "/")
	return strings.HasPrefix(s, "//") ||
		strings.HasPrefix(s, "/??/") ||
		strings.HasPrefix(s, "smb:") ||
		strings.HasPrefix(s, "file:")
}
