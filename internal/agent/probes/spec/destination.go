package spec

import "regexp"

var destinationKey = regexp.MustCompile(`(?i)^(hosts?|hostnames?|urls?|uris?|endpoints?|address(es)?|addr|servers?|targets?|dsn|brokers|nodes|socket(_path)?|connection_string|.*_(urls?|uris?|hosts?|endpoints?|address(es)?|addrs?|servers?))$`)

// DestinationPaths lists the dotted paths of the parameters that say where
// the agent connects: the ones a credential must not follow when they
// change, whether the schema marks them Destination or their name says
// so. A port alone is not listed by name: the same host owner receives the
// credential, and the http output and listeners carry ports that bind rather
// than reach. Few schemas mark them, so most are recognised by name, at any
// depth, secrets excluded.
func DestinationPaths(params []ParamSpec) []string {
	var out []string
	var walk func(prefix string, ps []ParamSpec)
	walk = func(prefix string, ps []ParamSpec) {
		for _, p := range ps {
			if !p.Secret && p.Kind != KindBlock && p.Kind != KindBlockList && (p.Destination || destinationKey.MatchString(p.Key)) {
				out = append(out, prefix+p.Key)
			}
			walk(prefix+p.Key+".", p.Fields)
		}
	}
	walk("", params)
	return out
}

// IsConnectTargetKey reports whether a parameter key names a place the agent
// connects to (a host, URL, endpoint, DSN, broker list, ...). Unlike
// DestinationPaths it is a key-only test and says nothing about secrecy: a
// caller that must read the address even from a secret parameter (service
// discovery that classifies what a probe monitors) uses this, while the
// credential rule keeps using DestinationPaths, which excludes secrets. A bare
// port is not a connect target by name, matching DestinationPaths.
func IsConnectTargetKey(key string) bool {
	return destinationKey.MatchString(key)
}
