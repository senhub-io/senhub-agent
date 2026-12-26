package agentmetrics

import "sync/atomic"

// ServicesMetricsSource exposes per-service classification counters.
// It is defined here (rather than imported from discover) to avoid an
// import cycle: a startup layer discovers the source and injects it via
// SetUncoveredServicesSource.
//
// Two counters are exposed on purpose:
//   - Uncovered: services a probe could monitor but none is configured to.
//   - Unknown: services whose owning process could not be read (typically
//     for lack of privilege). Without enough rights, everything lands in
//     "unknown" and the uncovered count drops to 0, which is falsely
//     reassuring; exposing "unknown" makes that blind spot visible.
type ServicesMetricsSource interface {
	Uncovered() (int, bool)
	Unknown() (int, bool)
}

// servicesSource holds the lazily injected source. Access is non-blocking
// and race-free via atomic.Pointer.
var servicesSource atomic.Pointer[ServicesMetricsSource]

// SetUncoveredServicesSource injects the services metrics source at
// startup. Passing nil clears it; readers then report no value.
func SetUncoveredServicesSource(s ServicesMetricsSource) {
	if s == nil {
		servicesSource.Store(nil)
		return
	}
	servicesSource.Store(&s)
}

// uncoveredServices returns the uncovered-services count from the source,
// if a source is set and has a fresh value. Non-blocking.
func uncoveredServices() (int, bool) {
	p := servicesSource.Load()
	if p == nil {
		return 0, false
	}
	return (*p).Uncovered()
}

// unknownServices returns the unknown-privilege count from the source,
// if a source is set and has a fresh value. Non-blocking.
func unknownServices() (int, bool) {
	p := servicesSource.Load()
	if p == nil {
		return 0, false
	}
	return (*p).Unknown()
}
