// Package discover classifies listening sockets observed on a host against the
// monitoring probes the agent actually runs. For each socket it decides whether
// an applied probe targets it, and reports a count of genuinely uncovered
// services. It performs no I/O: "covered" means a probe aims at the socket,
// never that the probe connects successfully.
package discover

import "sort"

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
	Type  string
	Ports []uint32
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

// Classify is pure: same inputs, same output, no I/O.
func Classify(listeners []Listener, applied []ProbeTarget, cat Catalog) Report {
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
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}
		candidates := cat.TypesForPort(l.Port)
		if len(candidates) == 0 {
			// Not in catalog is a separate category: it means we do not offer
			// monitoring for this service, not that the operator forgot to.
			v.Status = StatusNotInCatalog
			v.Reason = "no probe exists in the catalog for this service"
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}
		covered := false
		for _, t := range candidates {
			for _, p := range applied {
				if p.Type != t {
					continue
				}
				for _, pp := range p.Ports {
					if pp == l.Port {
						v.Status = StatusCovered
						v.Reason = "a probe targets this service"
						v.ProbeType = t
						covered = true
						break
					}
				}
				if covered {
					break
				}
			}
			if covered {
				break
			}
		}
		if !covered {
			v.Status = StatusUncovered
			v.ProbeType = candidates[0]
			if e, ok := cat.Entry(candidates[0]); ok && e.NeedsCredentials {
				v.Reason = "not monitored, needs an account and password"
			} else {
				v.Reason = "not monitored, no probe is configured"
			}
			rep.UncoveredCount++
		}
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
