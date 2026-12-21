package snmppoll

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

func TestSweepBudgeterGrowsOnCutAndShrinksWhenFast(t *testing.T) {
	b := newSweepBudgeter(&config{Interval: 30 * time.Second})
	if got := b.current(); got != 30*time.Second {
		t.Fatalf("initial budget = %v, want 30s", got)
	}

	if !b.observe(20*time.Second, true) {
		t.Fatal("cut sweep should change the budget")
	}
	if got := b.current(); got != time.Minute {
		t.Fatalf("budget after first cut = %v, want 1m0s (doubled)", got)
	}
	if !b.observe(90*time.Second, true) {
		t.Fatal("cut sweep should change the budget")
	}
	// 2*cur = 2m, elapsed*1.5 = 135s -> 2m, capped at 4*base.
	if got := b.current(); got != 2*time.Minute {
		t.Fatalf("budget after second cut = %v, want 2m0s", got)
	}
	b.observe(90*time.Second, true)
	if got := b.current(); got != 4*30*time.Second {
		t.Fatalf("budget should cap at 4x base, got %v", got)
	}

	// A comfortably fast sweep shrinks the budget toward twice its duration.
	if !b.observe(40*time.Second, false) {
		t.Fatal("fast sweep should shrink the budget")
	}
	if got := b.current(); got != 80*time.Second {
		t.Fatalf("budget after fast sweep = %v, want 1m20s", got)
	}
	// Not fast enough to shrink further: unchanged.
	if b.observe(70*time.Second, false) {
		t.Fatal("sweep at 2*elapsed >= cur should not change the budget")
	}
	// Never below base.
	b.observe(time.Second, false)
	b.observe(time.Second, false)
	if got := b.current(); got != 30*time.Second {
		t.Fatalf("budget shrank below base: %v", got)
	}
	if b.observe(time.Second, false) {
		t.Fatal("budget at base should not report a change")
	}
}

func TestIdentityReadsBypassBudgetButNotSilence(t *testing.T) {
	now := time.Now()
	cnt := &sweepCountingClient{fakeClient: &fakeClient{
		walkRawResult: map[string][]snmpRawBind{oidSysNameBase: {{OID: oidSysName, Value: []byte("sw")}}},
	}}
	sc := newSweepClient(cnt, 0, func() time.Time { return now })

	// The plain sweep client is already cut off.
	if _, err := sc.WalkRaw(oidSysNameBase); !errors.Is(err, errSweepBudget) {
		t.Fatalf("plain walk err = %v, want errSweepBudget", err)
	}

	sc2 := newSweepClient(cnt, 0, func() time.Time { return now })
	ic := identityReads(sc2)
	binds, err := ic.WalkRaw(oidSysNameBase)
	if err != nil {
		t.Fatalf("identity walk should reach the device: %v", err)
	}
	if len(binds) != 1 || cnt.reads != 1 {
		t.Fatalf("binds=%d reads=%d, want the read to reach the device", len(binds), cnt.reads)
	}
	if sc2.cut {
		t.Fatal("identity reads must not mark the sweep as cut")
	}

	// Silence still short-circuits without touching the device.
	sc2.silent = true
	if _, err := ic.WalkRaw(oidSysNameBase); !errors.Is(err, errSweepSilent) {
		t.Fatalf("silent identity walk err = %v, want errSweepSilent", err)
	}
	if cnt.reads != 1 {
		t.Fatalf("silent identity read reached the device: reads=%d", cnt.reads)
	}

	// A non-sweepClient is returned unchanged.
	fc := &fakeClient{}
	if got := identityReads(fc); got != snmpClient(fc) {
		t.Fatalf("identityReads wrapped a plain client: %T", got)
	}
}

// slowClient advances the test clock on every read, standing in for a large
// slow device whose walks each take a noticeable fraction of the budget.
type slowClient struct {
	*fakeClient
	clock *testClock
	delay time.Duration
}

func (c *slowClient) tick() { c.clock.t = c.clock.t.Add(c.delay) }

func (c *slowClient) Get(oids []string) ([]snmpVarBind, error) {
	c.tick()
	return c.fakeClient.Get(oids)
}

func (c *slowClient) BulkWalk(base string) ([]snmpVarBind, error) {
	c.tick()
	return c.fakeClient.BulkWalk(base)
}

func (c *slowClient) WalkRaw(base string) ([]snmpRawBind, error) {
	c.tick()
	return c.fakeClient.WalkRaw(base)
}

func TestASlowDeviceKeepsItsIdentityAndStaysPublished(t *testing.T) {
	s, _, c := newRekeyTestSourceWithClock(t)
	s.sweepClock = c.now
	slow := &slowClient{clock: c, delay: 25 * time.Second, fakeClient: &fakeClient{
		walkRawResult: map[string][]snmpRawBind{
			oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
			oidSysNameBase:      {{OID: oidSysName, Value: []byte("stack-1")}},
			oidDot1dBaseBridgeBase: {
				{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}},
			},
			ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
		},
	}}

	for i := 0; i < 6; i++ {
		c.t = c.t.Add(time.Minute)
		s.maybeSweep(slow, c.t)
		obs, ok := s.Observe()
		if !ok {
			t.Fatalf("sweep %d: Observe not ok; device went unpublished", i)
		}
		ids := devicesIn(obs)
		if len(ids) != 1 || ids[0] != "mac:00-1B-00-00-02-00" {
			t.Fatalf("sweep %d: device ids = %v, want [mac:00-1B-00-00-02-00]", i, ids)
		}
		for _, id := range ids {
			if strings.HasPrefix(id, "name:") {
				t.Fatalf("sweep %d: identity fell back to %q", i, id)
			}
		}
		if st := s.SweepState(); st != sweepStatePartial {
			t.Fatalf("sweep %d: SweepState = %v, want partial", i, st)
		}
	}
	if b := s.SweepBudget(); b <= 30*time.Second {
		t.Fatalf("budget did not grow above 30s: %v", b)
	}
}

func TestSweepStateTransitions(t *testing.T) {
	s, _, c := newRekeyTestSourceWithClock(t)
	if st := s.SweepState(); st != sweepStateNone {
		t.Fatalf("initial SweepState = %v, want none", st)
	}
	if _, ok := s.SweepAge(c.t); ok {
		t.Fatal("SweepAge ok before any sweep")
	}

	silent := silentDevice()
	c.t = c.t.Add(time.Minute)
	s.maybeSweep(silent, c.t)
	if st := s.SweepState(); st != sweepStateHeld {
		t.Fatalf("SweepState after failed sweep = %v, want held", st)
	}

	// Past the silence threshold the device is silent regardless of the
	// stored state.
	c.t = c.t.Add((silentAfterSweeps + 1) * s.interval)
	s.maybeSweep(silent, c.t)
	if st := s.SweepState(); st != sweepStateSilent {
		t.Fatalf("SweepState past silence threshold = %v, want silent", st)
	}

	// A device that answers everything quickly reaches ok and has an age.
	s2, _, c2 := newRekeyTestSourceWithClock(t)
	fast := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("lab-sw")}},
		oidDot1dBaseBridgeBase: {
			{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}},
		},
		ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
	}}
	c2.t = c2.t.Add(time.Minute)
	s2.maybeSweep(fast, c2.t)
	if st := s2.SweepState(); st != sweepStateOK {
		t.Fatalf("SweepState after complete sweep = %v, want ok", st)
	}
	if _, ok := s2.SweepAge(c2.t); !ok {
		t.Fatal("SweepAge not ok after a complete sweep")
	}
}

// A failed, uncut sweep measures an unreachable device, not a sweep: it must
// not throw away the budget learned on a slow one.
func TestAFailedSweepKeepsTheLearnedBudget(t *testing.T) {
	s := newEntitySource(&config{Target: "192.0.2.1", Interval: 30 * time.Second, TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }
	s.sweepClock = func() time.Time { return now }
	s.budgeter.observe(90*time.Second, true)
	learned := s.SweepBudget()

	s.maybeSweep(silentDevice(), now)

	if got := s.SweepBudget(); got != learned {
		t.Errorf("budget after a failed sweep = %v, want the learned %v", got, learned)
	}
}
