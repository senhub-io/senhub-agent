package snmppoll

import (
	"errors"
	"time"
)

// identityClient lets the identity reads made at the end of a sweep ignore
// the budget deadline: the identity is what keeps a device's id stable across
// sweeps, and a sweep that publishes without it rekeys the device. Silence
// still applies — a device that answered nothing fails fast here too.
type identityClient struct {
	snmpClient
	sc *sweepClient
}

// identityReads returns a view of c whose reads ignore the sweep budget.
func identityReads(c snmpClient) snmpClient {
	sc, ok := c.(*sweepClient)
	if !ok {
		return c
	}
	return &identityClient{snmpClient: sc, sc: sc}
}

func (i *identityClient) Get(oids []string) ([]snmpVarBind, error) {
	if i.sc.silent {
		return nil, errSweepSilent
	}
	binds, err := i.sc.snmpClient.Get(oids)
	i.sc.record(err)
	return binds, err
}

func (i *identityClient) BulkWalk(base string) ([]snmpVarBind, error) {
	if i.sc.silent {
		return nil, errSweepSilent
	}
	binds, err := i.sc.snmpClient.BulkWalk(base)
	i.sc.record(err)
	return binds, err
}

func (i *identityClient) WalkRaw(base string) ([]snmpRawBind, error) {
	if i.sc.silent {
		return nil, errSweepSilent
	}
	binds, err := i.sc.snmpClient.WalkRaw(base)
	i.sc.record(err)
	return binds, err
}

func (i *identityClient) GetRaw(oids []string) ([]snmpRawBind, error) {
	rg, ok := i.sc.snmpClient.(rawGetter)
	if !ok {
		return nil, errors.New("client cannot GET raw scalars")
	}
	if i.sc.silent {
		return nil, errSweepSilent
	}
	binds, err := rg.GetRaw(oids)
	i.sc.record(err)
	return binds, err
}

// maxSweepBudgetFactor caps the adaptive budget at a multiple of its base,
// so a pathological device cannot stretch one sweep across many cycles.
const maxSweepBudgetFactor = 4

// sweepBudgeter adapts the sweep budget to the device's observed sweep
// duration. Not safe for concurrent use; the caller holds the source's mutex.
type sweepBudgeter struct {
	base, max, cur time.Duration
}

func newSweepBudgeter(cfg *config) *sweepBudgeter {
	base := sweepBudget(cfg)
	return &sweepBudgeter{base: base, max: maxSweepBudgetFactor * base, cur: base}
}

func (b *sweepBudgeter) current() time.Duration {
	if b == nil {
		return 0
	}
	return b.cur
}

// observe records one sweep: cut means a walk was refused for budget. It
// returns true when the budget changed.
func (b *sweepBudgeter) observe(elapsed time.Duration, cut bool) bool {
	if b == nil {
		return false
	}
	prev := b.cur
	if cut {
		// Grow to at least 1.5x the observed duration so the next sweep
		// finishes, doubling as a floor to leave room to grow into.
		want := elapsed + elapsed/2
		if dbl := 2 * b.cur; dbl > want {
			want = dbl
		}
		b.cur = want
		if b.cur > b.max {
			b.cur = b.max
		}
	} else if 2*elapsed < b.cur {
		// Comfortably inside the budget: shrink toward twice the observed
		// duration, never below base.
		b.cur = 2 * elapsed
		if b.cur < b.base {
			b.cur = b.base
		}
	}
	return b.cur != prev
}

// sweepState is the outcome of the last topology sweep attempt.
type sweepState int

const (
	sweepStateNone sweepState = iota
	sweepStateOK
	sweepStatePartial
	sweepStateHeld
	sweepStateSilent
)

func (st sweepState) String() string {
	switch st {
	case sweepStateOK:
		return "ok"
	case sweepStatePartial:
		return "partial"
	case sweepStateHeld:
		return "held"
	case sweepStateSilent:
		return "silent"
	}
	return "none"
}

var sweepStates = []sweepState{sweepStateOK, sweepStatePartial, sweepStateHeld, sweepStateSilent}

// SweepState reports the state of the last sweep attempt, silent taking
// precedence. sweepStateNone before the first attempt.
func (s *snmpEntitySource) SweepState() sweepState {
	// silent() takes s.mu itself; it must not be held here.
	if s.silent() {
		return sweepStateSilent
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepState
}

// SweepAge is the time since the last complete sweep; ok=false when none
// happened yet.
func (s *snmpEntitySource) SweepAge(now time.Time) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastCompleteSweep.IsZero() {
		return 0, false
	}
	return now.Sub(s.lastCompleteSweep), true
}

// SweepBudget is the budget the next sweep will get.
func (s *snmpEntitySource) SweepBudget() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budgeter.current()
}
