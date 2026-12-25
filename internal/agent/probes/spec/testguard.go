package spec

import (
	"regexp"
	"strings"
)

// Ambient returns a pointer to v, for Probe.AmbientCredentials.
func Ambient(v bool) *bool {
	return &v
}

// UsesAmbientCredentials reports AmbientCredentials, true when unset.
func (s Probe) UsesAmbientCredentials() bool {
	return s.AmbientCredentials == nil || *s.AmbientCredentials
}

// Param returns the top-level parameter spec with that key or other name.
func (s Probe) Param(key string) (ParamSpec, bool) {
	return ParamNamed(s.Params, key)
}

// IsTarget reports whether the top-level key says where the probe connects:
// declared Destination, or recognised by IsTargetParam.
func (s Probe) IsTarget(key string) bool {
	if param, ok := s.Param(key); ok && (param.Destination || IsTargetParam(param.Key)) {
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

// The on-demand probe test judges a network path with the same rule and
// traversal as a revision; see NetworkPath and extensionhost.NetworkPathRefused.
