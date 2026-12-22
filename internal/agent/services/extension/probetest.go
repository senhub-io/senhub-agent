package extension

import (
	"context"
	"time"
)

// ProbeTestMaxSample bounds the points a probe test returns.
const ProbeTestMaxSample = 20

// Reasons a host gives when it refuses a probe test, beyond the probes package ones.
const (
	ProbeTestNotLicensed   = "type_not_licensed"
	ProbeTestAdoptMissing  = "adopt_target_missing"
	ProbeTestAdoptMismatch = "adopt_type_mismatch"
	ProbeTestAdoptDisabled = "target_disabled_locally"
)

type ProbeTest struct {
	Name     string
	Type     string
	Interval int            // seconds; 0 keeps the probe's own
	Params   map[string]any // JSON-decoded, secrets already resolved
	Adopts   string         // non-empty: start from the local probe of that name, Params replace only their own keys
	Deadline time.Duration
	Secrets  []string // values masked in every log line while the test runs
}

type ProbeTestPoint struct {
	Metric     string
	Attributes map[string]string
	Value      float64
	Unit       string
	Timestamp  time.Time
}

type ProbeTestResult struct {
	Status   string // ok, failed, timeout, refused
	Reason   string // set when refused
	Error    string // raw: the caller masks it
	Duration time.Duration
	Points   int
	Sample   []ProbeTestPoint // at most ProbeTestMaxSample
}

// ProbeTester is implemented by a Host that can run a probe test. It is
// separate from Host so that a host without it keeps compiling.
type ProbeTester interface {
	TestProbe(ctx context.Context, t ProbeTest) ProbeTestResult
}
