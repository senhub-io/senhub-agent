// Package discover classifies listening sockets observed on a host against the
// monitoring probes the agent actually runs. For each socket it decides whether
// an applied probe targets it, and reports a count of genuinely uncovered
// services. It performs no I/O: "covered" means a probe aims at the socket,
// never that the probe connects successfully.
package discover

import (
	"net"
	"sort"
	"strings"
)

// Listener is one observed listening socket, reduced to the facts that are safe
// to display. It deliberately carries no command line and no environment: those
// can contain passwords. ProcessVisible is false when the operating system
// withheld the owning process; Program is then empty and the verdict is Unknown.
type Listener struct {
	Program        string
	ListenAddress  string
	Port           uint32
	Transport      string
	ProcessVisible bool
	// LocalOnly is true when the socket is bound to a loopback address, i.e. it
	// is reachable only from this host. The address itself is not displayed.
	LocalOnly bool
}

// ProbeTarget is one enabled, applied probe reduced to what it monitors. Only
// probes enabled in the applied configuration may appear here: a disabled probe
// covers nothing.
type ProbeTarget struct {
	Type string
	// Hosts are the configured target hosts, parsed from the probe's address
	// parameters (never the raw value). Empty when no host could be parsed,
	// even if a target parameter was present.
	Hosts []string
	// TargetConfigured is true when the probe declares a target parameter,
	// whether or not a host could be parsed from it. False means no target at
	// all, which denotes this machine (the probe binds locally).
	TargetConfigured bool
	Ports            []uint32
}

// CatalogEntry describes one probe type compiled into this build.
type CatalogEntry struct {
	Type             string
	DefaultPorts     []uint32
	NeedsCredentials bool
}

// Catalog answers which probe types could monitor a service on a given port.
type Catalog struct {
	byType map[string]CatalogEntry
}

// NewCatalog builds a Catalog from the compiled probe set.
func NewCatalog(entries []CatalogEntry) Catalog {
	m := make(map[string]CatalogEntry, len(entries))
	for _, e := range entries {
		m[e.Type] = e
	}
	return Catalog{byType: m}
}

// TypesForPort returns the sorted probe types whose default ports include port.
func (c Catalog) TypesForPort(port uint32) []string {
	var out []string
	for _, e := range c.byType {
		for _, p := range e.DefaultPorts {
			if p == port {
				out = append(out, e.Type)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// Entry returns the catalog entry for a probe type.
func (c Catalog) Entry(probeType string) (CatalogEntry, bool) {
	e, ok := c.byType[probeType]
	return e, ok
}

// Status is the classification outcome for one listener.
type Status string

const (
	// StatusCovered means an applied probe targets this socket.
	StatusCovered Status = "covered"
	// StatusUncovered means a probe type exists but no applied probe targets it.
	StatusUncovered Status = "uncovered"
	// StatusUnknown means the owning process could not be inspected.
	StatusUnknown Status = "unknown"
	// StatusNotInCatalog means no probe type exists for this service at all;
	// it is not an operator oversight and is not counted as uncovered.
	StatusNotInCatalog Status = "not_in_catalog"
)

// Verdict is the classification of a single listener.
type Verdict struct {
	Program       string
	ListenAddress string
	Port          uint32
	Transport     string
	Status        Status
	Reason        string
	ProbeType     string
	LocalOnly     bool
}

// Report is the result of classifying all listeners on a host.
type Report struct {
	Verdicts       []Verdict
	UncoveredCount int
	// UnknownCount is the number of listeners whose owning process could not
	// be read. A nonzero value means the uncovered count is a floor, not the
	// whole truth: privilege was missing for some sockets.
	UnknownCount int
}

// statusOrder ranks verdicts for display: the services an operator must act on
// come first (uncovered), then those we could not judge (unknown), then the
// monitored ones (covered), and last the services we offer no probe for.
func statusOrder(s Status) int {
	switch s {
	case StatusUncovered:
		return 0
	case StatusUnknown:
		return 1
	case StatusCovered:
		return 2
	default: // StatusNotInCatalog
		return 3
	}
}

// Classify determines, for each listener, whether it is covered by an applied
// probe, uncovered, unknown, or absent from the catalog. It is pure: no I/O,
// and probe target hosts are never included in verdicts.
//
// Applied probes are consulted before the catalog, so a probe on a non-default
// port still counts as coverage; and a probe is coverage only when its target
// is this machine (localHost.Locate), so a probe aimed at another host leaves a
// local service uncovered.
func Classify(listeners []Listener, applied []ProbeTarget, cat Catalog, localHost LocalHost) Report {
	rep := Report{Verdicts: make([]Verdict, 0, len(listeners))}
	for _, l := range listeners {
		v := Verdict{
			Program:       l.Program,
			ListenAddress: l.ListenAddress,
			Port:          l.Port,
			Transport:     l.Transport,
			LocalOnly:     l.LocalOnly,
		}

		// A hidden process must never be reported as covered: without knowing
		// the owner we cannot claim the socket belongs to a monitored service.
		if !l.ProcessVisible {
			v.Status = StatusUnknown
			v.Reason = "process not visible, insufficient privilege to read it"
			rep.UnknownCount++
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}

		// Applied probes take precedence over the catalog: a probe on a
		// non-standard port still counts as coverage.
		coveredType := ""
		undecidedType := ""
		for _, p := range applied {
			if !portInList(l.Port, p.Ports) {
				continue
			}
			local, undecided := probeCoversLocally(p, localHost)
			if local {
				coveredType = p.Type
				break
			}
			if undecided && undecidedType == "" {
				undecidedType = p.Type
			}
			// Neither local nor undecided: the probe targets a remote host
			// and provides no coverage here; ignore it.
		}

		if coveredType != "" {
			v.Status = StatusCovered
			v.ProbeType = coveredType
			v.Reason = "a probe targets this service"
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}
		if undecidedType != "" {
			v.Status = StatusUncovered
			v.ProbeType = undecidedType
			v.Reason = "a probe is configured on this port, but its target host could not be confirmed as this machine"
			rep.UncoveredCount++
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}

		// No local or undecided applied probe on this port: fall back to the
		// catalog.
		candidates := cat.TypesForPort(l.Port)
		if len(candidates) == 0 {
			// Not in catalog is a separate category: it means we do not offer
			// monitoring for this service, not that the operator forgot to.
			v.Status = StatusNotInCatalog
			v.Reason = "no probe exists in the catalog for this service"
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}
		v.Status = StatusUncovered
		v.ProbeType = candidates[0]
		if e, ok := cat.Entry(candidates[0]); ok && e.NeedsCredentials {
			v.Reason = "not monitored, needs an account and password"
		} else {
			v.Reason = "not monitored, no probe is configured"
		}
		rep.UncoveredCount++
		rep.Verdicts = append(rep.Verdicts, v)
	}
	sort.Slice(rep.Verdicts, func(i, j int) bool {
		a, b := rep.Verdicts[i], rep.Verdicts[j]
		if oa, ob := statusOrder(a.Status), statusOrder(b.Status); oa != ob {
			return oa < ob
		}
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Transport != b.Transport {
			return a.Transport < b.Transport
		}
		return a.Program < b.Program
	})
	return rep
}

// LocalHost holds the names and addresses that denote this machine, so a
// probe target can be judged local without any DNS lookup.
type LocalHost struct {
	names map[string]bool // lowercased host names that mean this machine
	ips   map[string]bool // textual IP addresses bound on this machine
}

// NewLocalHost builds the set from this machine's host name, an optional
// operator-configured name override (may be empty), and the textual IPs of
// its interfaces. All names are lowercased; "localhost" is always included;
// a host name is also added under its short form (the part before the first dot).
func NewLocalHost(hostname, override string, ips []string) LocalHost {
	lh := LocalHost{
		names: map[string]bool{},
		ips:   map[string]bool{},
	}
	lh.names["localhost"] = true
	for _, name := range []string{hostname, override} {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		lh.names[name] = true
		if short, _, found := strings.Cut(name, "."); found {
			lh.names[short] = true
		}
	}
	for _, ip := range ips {
		parsed := net.ParseIP(strings.TrimSpace(ip))
		if parsed == nil {
			continue
		}
		lh.ips[parsed.String()] = true
	}
	return lh
}

// Locate judges a probe target string.
//
//	local   = true  : the target denotes this machine (so a probe on it covers a local socket)
//	decided = false : the target is a host NAME that is neither localhost nor a known
//	                  name of this machine; it cannot be resolved here without DNS,
//	                  so we refuse to guess (caller must not say "covered").
//
// Rules (no I/O, no DNS):
//   - empty target (after trim) -> local=true, decided=true (no host = bound locally)
//   - "localhost" (case-insensitive) -> local=true, decided=true
//   - if net.ParseIP(target) != nil:
//     IsLoopback() or IsUnspecified() -> local=true, decided=true;
//     otherwise local = (the textual IP is in lh.ips), decided=true
//   - otherwise (a name): if the lowercased name is in lh.names -> local=true, decided=true;
//     otherwise -> local=false, decided=FALSE (undecidable without DNS)
func (lh LocalHost) Locate(target string) (local bool, decided bool) {
	target = strings.TrimSpace(target)
	if target == "" {
		return true, true
	}
	if strings.ToLower(target) == "localhost" {
		return true, true
	}
	if ip := net.ParseIP(target); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return true, true
		}
		return lh.ips[ip.String()], true
	}
	if lh.names[strings.ToLower(target)] {
		return true, true
	}
	return false, false
}

// probeCoversLocally judges whether an applied probe, matched on a port,
// targets THIS machine. local is true when the probe clearly targets this
// host; undecided is true when it cannot be told (a target is configured but
// no host parsed, or a host name that is neither this machine nor resolvable
// here without DNS). A probe with no configured target binds locally, so it is
// local. For a list of hosts, the probe is local as soon as one host is this
// machine.
func probeCoversLocally(p ProbeTarget, localHost LocalHost) (local bool, undecided bool) {
	if !p.TargetConfigured {
		return true, false
	}
	if len(p.Hosts) == 0 {
		return false, true
	}
	anyUndecided := false
	for _, h := range p.Hosts {
		loc, decided := localHost.Locate(h)
		if decided && loc {
			return true, false
		}
		if !decided {
			anyUndecided = true
		}
		// decided && !loc: a remote host, ignored.
	}
	if anyUndecided {
		return false, true
	}
	return false, false
}

// portInList reports whether port appears in ports.
func portInList(port uint32, ports []uint32) bool {
	for _, p := range ports {
		if p == port {
			return true
		}
	}
	return false
}
