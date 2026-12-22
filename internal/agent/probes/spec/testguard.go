package spec

import (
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

// HasUNCPath reports whether v (string, []any, []string, map[string]any, nested)
// holds a string starting with `\\`, `//`, `smb:`, or `file:`. Leading
// whitespace and UTF-8 BOMs are ignored, and scheme matching is case-insensitive.
func HasUNCPath(v any) bool {
	switch value := v.(type) {
	case string:
		value = strings.TrimLeftFunc(value, func(r rune) bool {
			return r == '\uFEFF' || unicode.IsSpace(r)
		})
		value = strings.ToLower(value)
		return strings.HasPrefix(value, `\\`) ||
			strings.HasPrefix(value, "//") ||
			strings.HasPrefix(value, "smb:") ||
			strings.HasPrefix(value, "file:")
	case []any:
		for _, item := range value {
			if HasUNCPath(item) {
				return true
			}
		}
	case []string:
		for _, item := range value {
			if HasUNCPath(item) {
				return true
			}
		}
	case map[string]any:
		for _, item := range value {
			if HasUNCPath(item) {
				return true
			}
		}
	}
	return false
}
