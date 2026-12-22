package otlp

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// splitEndpointScheme splits an optional URL scheme off an OTLP endpoint
// value. The exporters' WithEndpoint expects host:port, so a value written
// as a URL (the form most OTel docs show, e.g. http://collector:4318) must
// have its scheme removed before it is stored. The scheme additionally
// carries TLS intent: http means plaintext, https means TLS. tls is nil
// when the value has no scheme, leaving the TLS decision to the tls block.
func splitEndpointScheme(raw string) (hostPort string, tls *bool, err error) {
	if !strings.Contains(raw, "://") {
		if err := checkHostPort(raw); err != nil {
			return "", nil, err
		}
		return raw, nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return "", nil, fmt.Errorf("invalid endpoint URL: %w", urlErr.Err)
		}
		return "", nil, errors.New("invalid endpoint URL")
	}
	if u.User != nil {
		return "", nil, fmt.Errorf("endpoint: credentials do not belong in the endpoint; use headers")
	}
	var tlsVal bool
	switch u.Scheme {
	case "http":
		tlsVal = false
	case "https":
		tlsVal = true
	default:
		return "", nil, fmt.Errorf("unsupported scheme %q in endpoint: only http:// and https:// are accepted; give host:port otherwise", u.Scheme)
	}
	if u.Path != "" && u.Path != "/" {
		return "", nil, fmt.Errorf("endpoint must be host:port; the URL path is set by the signal (got %q)", u.Path)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", nil, fmt.Errorf("endpoint must be host:port; query and fragment are not allowed")
	}
	if u.Hostname() == "" {
		return "", nil, fmt.Errorf("endpoint has an empty host; give host:port")
	}
	if err := checkHostPort(u.Host); err != nil {
		return "", nil, err
	}
	return u.Host, &tlsVal, nil
}

// checkHostPort refuses credentials, which belong in headers, and percent escapes,
// because gRPC decodes them and may dial a different host than written.
// IPv6 zones and Unix socket paths may legitimately contain "%" or "@".
// Errors never quote the endpoint because it may carry a credential.
func checkHostPort(hostPort string) error {
	if lower := strings.ToLower(hostPort); strings.HasPrefix(lower, "unix:") ||
		strings.HasPrefix(lower, "unix-abstract:") {
		return nil
	}
	if strings.Contains(hostPort, "@") {
		return errors.New("credentials do not belong in the endpoint; use headers")
	}
	if !strings.Contains(hostPort, "%") || zoneIndex(hostPort) >= 0 {
		return nil
	}
	return errors.New("endpoint must be host:port; percent escapes are not allowed")
}

// zoneIndex returns the index of the "%" that opens the zone of a bracketed
// IPv6 address, or -1 if hostPort does not contain a valid zone.
func zoneIndex(hostPort string) int {
	if !strings.HasPrefix(hostPort, "[") {
		return -1
	}
	percent := strings.IndexByte(hostPort, '%')
	if percent <= 1 || net.ParseIP(hostPort[1:percent]) == nil {
		return -1
	}
	closeBracket := strings.IndexByte(hostPort[percent+1:], ']')
	if closeBracket <= 0 {
		return -1
	}
	closeBracket += percent + 1
	if strings.Contains(hostPort[closeBracket+1:], "%") {
		return -1
	}
	return percent
}

// grpcEndpoint escapes the percent that opens an IPv6 zone because gRPC decodes
// percent escapes in its target; an unescaped zone such as "%eth0" or "%31"
// would otherwise fail or name another address.
func grpcEndpoint(hostPort string) string {
	percent := zoneIndex(hostPort)
	if percent < 0 {
		return hostPort
	}
	closeBracket := strings.IndexByte(hostPort[percent+1:], ']') + percent + 1
	zone := hostPort[percent+1 : closeBracket]
	if len(zone) > 2 && strings.HasPrefix(zone, "25") {
		return hostPort
	}
	return hostPort[:percent] + "%25" + hostPort[percent+1:]
}

// fallbackEndpointScheme remembers a fallback endpoint's original value and
// the TLS intent carried by its URL scheme until the root TLS outcome is
// final.
type fallbackEndpointScheme struct {
	entry string
	tls   *bool
}

// tlsEnabledExplicit reports whether a raw tls block sets `enabled`
// explicitly, so a URL scheme may only steer TLS when the operator did
// not state it.
func tlsEnabledExplicit(raw interface{}) bool {
	m := readStringKeyedMap(raw)
	if m == nil {
		return false
	}
	_, ok := m["enabled"].(bool)
	return ok
}
