package snmppoll

import (
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"senhub-agent.go/internal/agent/services/entity"
)

// iolClient answers the identity walks of a polled IOS-on-Linux switch: its
// sysName, its own engineID, the shared (ambiguous) bridge address, and the
// ifType/ifPhysAddress columns with an ethernet (ifType=6) port set.
func iolClient(name string, engine []byte, ifMACs [4][]byte) snmpClient {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase:      {{OID: oidSysName, Value: []byte(name)}},
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: engine}},
		oidDot1dBaseBridgeBase: {
			{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0xCC, 0xCC, 0x00, 0x00, 0x00, 0x02}},
		},
		ifName: {{OID: ifName + ".1", Value: []byte("Et0/0")}},
	}}
	for i := 1; i <= 6; i++ {
		typ := 24
		if i <= 4 {
			typ = 6
		} else if i == 5 {
			typ = 1
		}
		fc.walkRawResult[ifType] = append(fc.walkRawResult[ifType],
			snmpRawBind{OID: ifType + "." + itoa(i), Type: gosnmp.Integer, Value: typ})
	}
	for i, mac := range ifMACs {
		fc.walkRawResult[ifPhysAddr] = append(fc.walkRawResult[ifPhysAddr],
			snmpRawBind{OID: ifPhysAddr + "." + itoa(i+1), Type: gosnmp.OctetString, Value: mac})
	}
	return fc
}

// Two distinct IOL switches reply with the same bridge address: the id
// "mac:CC-CC-00-00-00-02" is ambiguous, neither may claim it. Their port
// MACs (AA-BB-CC-…) are locally administered, so each falls to its engine id.
func TestAmbiguousBridge_TwoIOLSwitchesGetDistinctIDs(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	const badID = "mac:CC-CC-00-00-00-02"
	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	c := &testClock{t: time.Now()}
	s1, _ := newLegacyGuardSource(t, "192.0.2.21", reg, c.now)
	s2, _ := newLegacyGuardSource(t, "192.0.2.22", reg, c.now)

	swp1 := iolClient("SW1.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
		[4][]byte{
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x10},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x20},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x30},
		})
	swp2 := iolClient("SW2.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00},
		[4][]byte{
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x10},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x20},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x30},
		})

	// One sweep each while the registry is still warming.
	for _, tc := range []struct {
		s *snmpEntitySource
		c snmpClient
	}{
		{s1, swp1},
		{s2, swp2},
	} {
		c.t = c.t.Add(time.Minute)
		tc.s.maybeSweep(tc.c, c.t)
		if obs, ok := tc.s.Observe(); ok {
			for _, id := range devicesIn(obs) {
				if id == badID {
					t.Fatalf("published %q while warming", badID)
				}
			}
		}
	}

	// Leave the warmup window, then sweep each source twice.
	reg.started = c.t.Add(-time.Hour)
	for round := 0; round < 2; round++ {
		for _, tc := range []struct {
			s *snmpEntitySource
			c snmpClient
		}{
			{s1, swp1},
			{s2, swp2},
		} {
			c.t = c.t.Add(time.Minute)
			tc.s.maybeSweep(tc.c, c.t)
			if obs, ok := tc.s.Observe(); ok {
				for _, id := range devicesIn(obs) {
					if id == badID {
						t.Errorf("observation published ambiguous id %q, devices %v", badID, devicesIn(obs))
					}
				}
			}
		}
	}

	if got := s1.DeviceID(); got != "engine:800000090300aabbcc000100" {
		t.Errorf("SW1 id = %q, want engine:800000090300aabbcc000100", got)
	}
	if got := s2.DeviceID(); got != "engine:800000090300aabbcc000200" {
		t.Errorf("SW2 id = %q, want engine:800000090300aabbcc000200", got)
	}
}

// The same machine reachable through two addresses answers identically: the
// shared bridge address is not ambiguous and both targets keep it as id.
func TestAmbiguousBridge_SameDeviceTwoAddressesIsNotAmbiguous(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	c := &testClock{t: time.Now()}
	s1, _ := newLegacyGuardSource(t, "192.0.2.21", reg, c.now)
	s2, _ := newLegacyGuardSource(t, "192.0.2.22", reg, c.now)

	mac := [4][]byte{
		{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
		{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x10},
		{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x20},
		{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x30},
	}
	client := iolClient("SW1.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00}, mac)

	// Warm up, then leave the warmup window before the real sweeps.
	c.t = c.t.Add(time.Minute)
	s1.maybeSweep(client, c.t)
	s1.Observe()
	c.t = c.t.Add(time.Minute)
	s2.maybeSweep(client, c.t)
	s2.Observe()
	reg.started = c.t.Add(-time.Hour)

	sweepFor(s1, c, client, 2, time.Minute)
	sweepFor(s2, c, client, 2, time.Minute)

	if got := s1.DeviceID(); got != "mac:CC-CC-00-00-00-02" {
		t.Errorf("target 1 id = %q, want mac:CC-CC-00-00-00-02", got)
	}
	if got := s2.DeviceID(); got != "mac:CC-CC-00-00-00-02" {
		t.Errorf("target 2 id = %q, want mac:CC-CC-00-00-00-02", got)
	}
}

// While the registry is warming, no observation may publish any network
// device under a "mac:" id.
func TestAmbiguousBridge_NothingMacPublishedWhileWarming(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	reg.started = time.Now()
	c := &testClock{t: time.Now()}
	s, _ := newLegacyGuardSource(t, "192.0.2.21", reg, c.now)

	swp1 := iolClient("SW1.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
		[4][]byte{
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x10},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x20},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x30},
		})

	c.t = c.t.Add(time.Minute)
	s.maybeSweep(swp1, c.t)
	obs, ok := s.Observe()
	if !ok {
		return
	}
	for _, id := range devicesIn(obs) {
		if len(id) >= 4 && id[:4] == "mac:" {
			t.Errorf("published mac id %q while warming, devices %v", id, devicesIn(obs))
		}
	}
}

// A device that already published under the ambiguous bridge id migrates to
// its fallback id via a declared rekey: same_as(basis=rekey) then a delete
// with reason rekeyed; the late twin never publishes the ambiguous id.
func TestAmbiguousBridge_LateTwinMigratesThePublishedID(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	const badID = "mac:CC-CC-00-00-00-02"
	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	reg.started = time.Now().Add(-time.Hour)
	c := &testClock{t: time.Now()}
	s1, recA := newLegacyGuardSource(t, "192.0.2.21", reg, c.now)
	s2, _ := newLegacyGuardSource(t, "192.0.2.22", reg, c.now)

	swp1 := iolClient("SW1.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
		[4][]byte{
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x10},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x20},
			{0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x30},
		})
	swp2 := iolClient("SW2.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00},
		[4][]byte{
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x10},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x20},
			{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x30},
		})

	// SW1 alone publishes the ambiguous bridge id.
	c.t = c.t.Add(time.Minute)
	s1.maybeSweep(swp1, c.t)
	published := false
	if obs, ok := s1.Observe(); ok {
		for _, id := range devicesIn(obs) {
			if id == badID {
				published = true
			}
		}
	}
	if !published {
		t.Fatalf("SW1 alone did not publish %q", badID)
	}

	// SW2 shows up and claims the same bridge address.
	c.t = c.t.Add(time.Minute)
	s2.maybeSweep(swp2, c.t)
	if obs, ok := s2.Observe(); ok {
		for _, id := range devicesIn(obs) {
			if id == badID {
				t.Errorf("SW2 published ambiguous id %q", badID)
			}
		}
	}

	// SW1 re-sweeps: it must move off the ambiguous id and announce a rekey.
	c.t = c.t.Add(time.Minute)
	s1.maybeSweep(swp1, c.t)
	announce := false
	if obs, ok := s1.Observe(); ok {
		for _, id := range devicesIn(obs) {
			if id == badID {
				t.Errorf("SW1 still publishes ambiguous id %q", badID)
			}
		}
		for _, rel := range obs.Relations {
			if rel.Type != entity.RelSameAs {
				continue
			}
			if fmtID(rel.FromID) == "engine:800000090300aabbcc000100" && fmtID(rel.ToID) == badID &&
				rel.Attributes["toise.relationship.basis"] == "rekey" {
				announce = true
			}
		}
	}
	if !announce {
		t.Errorf("no same_as(basis=rekey) relation from engine:800000090300aabbcc000100 to %q", badID)
	}

	// The old id must eventually be deleted with reason rekeyed.
	for i := 0; i < entity.RekeyAnnounceCycles+2; i++ {
		s1.Observe()
	}
	if got := recA.retiredOwnedBy(t, badID); len(got) == 0 {
		t.Errorf("no rekeyed delete recorded for %q", badID)
	}

	if got := s1.DeviceID(); got != "engine:800000090300aabbcc000100" {
		t.Errorf("SW1 id = %q, want engine:800000090300aabbcc000100", got)
	}
	if got := s2.DeviceID(); got != "engine:800000090300aabbcc000200" {
		t.Errorf("SW2 id = %q, want engine:800000090300aabbcc000200", got)
	}
}

// fmtID renders a relation side's network device id, if present.
func fmtID(side map[string]any) string {
	v, ok := side[idKeyNetworkDevice]
	if !ok {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	default:
		return ""
	}
}

// Same two IOL switches with a shared bridge address, but their ifPhysAddress
// are universal (first octet 0x00): the bridge id is discarded and the first
// port MAC becomes the identity rung for each switch.
func TestAmbiguousBridge_UniversalPortMACIsTheNextRung(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	const badID = "mac:CC-CC-00-00-00-02"
	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	c := &testClock{t: time.Now()}
	s1, _ := newLegacyGuardSource(t, "192.0.2.21", reg, c.now)
	s2, _ := newLegacyGuardSource(t, "192.0.2.22", reg, c.now)

	swp1 := iolClient("SW1.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x01, 0x00},
		[4][]byte{
			{0x00, 0x1B, 0x00, 0x00, 0x01, 0x00},
			{0x00, 0x1B, 0x00, 0x00, 0x01, 0x10},
			{0x00, 0x1B, 0x00, 0x00, 0x01, 0x20},
			{0x00, 0x1B, 0x00, 0x00, 0x01, 0x30},
		})
	swp2 := iolClient("SW2.virl.info",
		[]byte{0x80, 0x00, 0x00, 0x09, 0x03, 0x00, 0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00},
		[4][]byte{
			{0x00, 0x1B, 0x00, 0x00, 0x02, 0x00},
			{0x00, 0x1B, 0x00, 0x00, 0x02, 0x10},
			{0x00, 0x1B, 0x00, 0x00, 0x02, 0x20},
			{0x00, 0x1B, 0x00, 0x00, 0x02, 0x30},
		})

	// One sweep each while the registry is still warming.
	for _, tc := range []struct {
		s *snmpEntitySource
		c snmpClient
	}{
		{s1, swp1},
		{s2, swp2},
	} {
		c.t = c.t.Add(time.Minute)
		tc.s.maybeSweep(tc.c, c.t)
		if obs, ok := tc.s.Observe(); ok {
			for _, id := range devicesIn(obs) {
				if id == badID {
					t.Fatalf("published %q while warming", badID)
				}
			}
		}
	}

	// Leave the warmup window, then sweep each source twice.
	reg.started = c.t.Add(-time.Hour)
	for round := 0; round < 2; round++ {
		for _, tc := range []struct {
			s *snmpEntitySource
			c snmpClient
		}{
			{s1, swp1},
			{s2, swp2},
		} {
			c.t = c.t.Add(time.Minute)
			tc.s.maybeSweep(tc.c, c.t)
			if obs, ok := tc.s.Observe(); ok {
				for _, id := range devicesIn(obs) {
					if id == badID {
						t.Errorf("observation published ambiguous id %q, devices %v", badID, devicesIn(obs))
					}
				}
			}
		}
	}

	if got := s1.DeviceID(); got != "mac:00-1B-00-00-01-00" {
		t.Errorf("SW1 id = %q, want mac:00-1B-00-00-01-00", got)
	}
	if got := s2.DeviceID(); got != "mac:00-1B-00-00-02-00" {
		t.Errorf("SW2 id = %q, want mac:00-1B-00-00-02-00", got)
	}
}

// Ensure the ambiguous-ID flag survives a restart via persisted state.
func TestAmbiguousID_SurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	r1 := newPolledRegistry()
	r1.stateDir = func() string { return dir }

	id := "mac:CC-CC-00-00-00-02"
	now := time.Now()
	r1.claimID(id, "192.0.2.21:161", deviceIdentity{SysName: "SW1.virl.info"}, now)
	_, collided, _ := r1.claimID(id, "192.0.2.22:161", deviceIdentity{SysName: "SW2.virl.info"}, now)
	if !collided {
		t.Fatalf("expected second claim of %q to collide", id)
	}
	if !r1.isAmbiguous(id) {
		t.Fatalf("expected %q to be ambiguous in r1", id)
	}

	r2 := newPolledRegistry()
	r2.stateDir = func() string { return dir }
	if !r2.isAmbiguous(id) {
		t.Fatalf("expected %q to remain ambiguous after restart", id)
	}
	if r2.isAmbiguous("mac:00-1B-00-00-01-00") {
		t.Fatalf("unexpected ambiguity for unrelated id in r2")
	}

	r3 := newPolledRegistry()
	r3.stateDir = func() string { return "" }
	if r3.isAmbiguous(id) {
		t.Fatalf("unexpected ambiguity for %q in memory-only r3", id)
	}
}
