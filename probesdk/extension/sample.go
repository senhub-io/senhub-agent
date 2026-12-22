package extension

import "senhub-agent.go/internal/agent/services/datasample"

type (
	// SampleProbe is one probe's points as Sample returns them.
	SampleProbe = datasample.Probe
	// SamplePoint is one point the probe handed to the outputs, attributes masked.
	SamplePoint = datasample.Point
)

// Sample returns the last points each probe handed to the outputs, kept in
// memory only (at most 50 per probe, 10 per metric), newest last: probe ""
// for every probe, points per probe from 1 to 50 (20 below 1). It starts
// no collection.
func Sample(probe string, points int) []SampleProbe {
	return datasample.Default().Snapshot(probe, points)
}
