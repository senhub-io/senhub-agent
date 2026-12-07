package snmppoll

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"senhub-agent.go/internal/agent/services/entity"
)

// legacyGuardClient answers the identity walks of a polled switch: a sysName,
// a shared engine id (testEngineID) and its own bridge address, so the device
// resolves to its own mac: id while its legacy spelling is the shared
// engine: id. No LLDP: the neighbour walks stay empty.
func legacyGuardClient(name string, mac []byte) snmpClient {
	return &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase:         {{OID: oidSysName, Value: []byte(name)}},
		oidSnmpEngineIDBase:    {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidDot1dBaseBridgeBase: {{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: mac}},
		ifName:                 {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
	}}
}

// newLegacyGuardSource builds one source over the given shared registry,
// recording its published events, with its clock driven by clock.
func newLegacyGuardSource(t *testing.T, target string, reg *polledRegistry, clock func() time.Time) (*snmpEntitySource, *recordedDeletes) {
	t.Helper()
	rec := &recordedDeletes{}
	s := newEntitySource(&config{Target: target, Port: 161, TopologyInterval: time.Minute}, testLogger(t))
	s.registry = reg
	s.publish = rec.publish
	s.now = clock
	return s, rec
}

// sameAsToEngine reports whether obs carries a same_as relation whose old
// side is the shared engine id.
func sameAsToEngine(obs entity.Observation) bool {
	for _, rel := range obs.Relations {
		from := fmt.Sprint(rel.FromID[idKeyNetworkDevice])
		to := fmt.Sprint(rel.ToID[idKeyNetworkDevice])
		if strings.HasPrefix(from, "engine:"+testEngineIDHex) || strings.HasPrefix(to, "engine:"+testEngineIDHex) {
			return true
		}
	}
	return false
}

// rekeyBasis reports whether one of obs's relations toward the shared engine
// id carries basis "rekey".
func rekeyBasisToEngine(obs entity.Observation) bool {
	for _, rel := range obs.Relations {
		to := fmt.Sprint(rel.ToID[idKeyNetworkDevice])
		if !strings.HasPrefix(to, "engine:"+testEngineIDHex) {
			continue
		}
		if b, _ := rel.Attributes["toise.relationship.basis"].(string); b == "rekey" {
			return true
		}
	}
	return false
}

// hasEngineDeletes reports whether any recorded delete retires an entity
// keyed on the shared engine id.
func hasEngineDeletes(rec *recordedDeletes) bool {
	for _, ev := range rec.events {
		if ev.Kind != entity.EntityDelete || ev.Entity == nil {
			continue
		}
		if strings.HasPrefix(fmt.Sprint(ev.Entity.ID[idKeyNetworkDevice]), "engine:"+testEngineIDHex) {
			return true
		}
	}
	return false
}

// Two distinct devices can carry the same engine id (copied with a
// configuration). Neither may migrate away from it: two same_as aliases
// toward one old id would let the consumer group them and retire each
// other's entities.
func TestMigration_SharedLegacyEngineIDIsNotMigrated(t *testing.T) {
	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	c := &testClock{t: time.Now()}
	sA, recA := newLegacyGuardSource(t, "192.0.2.11", reg, c.now)
	sB, recB := newLegacyGuardSource(t, "192.0.2.12", reg, c.now)
	cliA := legacyGuardClient("sw-a", []byte{0x00, 0x1b, 0x00, 0x11, 0x00, 0x01})
	cliB := legacyGuardClient("sw-b", []byte{0x00, 0x1b, 0x00, 0x12, 0x00, 0x02})

	// First round while the registry warms: both targets register their
	// proposal, nothing is armed.
	sweepFor(sA, c, cliA, 1, time.Minute)
	sweepFor(sB, c, cliB, 1, time.Minute)

	// The warm-up window is past; each target sweeps a second time. Each
	// now sees the other's fresh proposal of the same engine id: the id is
	// marked ambiguous and neither migration is armed.
	reg.started = c.t.Add(-time.Hour)
	sweepFor(sA, c, cliA, 1, time.Minute)
	sweepFor(sB, c, cliB, 1, time.Minute)

	// Several observation cycles past the sweeps: nothing is ever emitted.
	for _, s := range []*snmpEntitySource{sA, sB} {
		for i := 0; i < 3; i++ {
			c.t = c.t.Add(time.Minute)
			s.Observe()
		}
	}
	for _, s := range []*snmpEntitySource{sA, sB} {
		if len(s.migrations) != 0 {
			t.Errorf("target %s armed %d migrations for a shared engine id, want none",
				s.cfg.Target, len(s.migrations))
		}
		obs := entity.Observation{}
		s.announceMigrations(&obs)
		if sameAsToEngine(obs) {
			t.Errorf("target %s emitted a same_as relation toward the shared engine id", s.cfg.Target)
		}
	}
	if hasEngineDeletes(recA) {
		t.Errorf("target 192.0.2.11 retired entities keyed on the shared engine id")
	}
	if hasEngineDeletes(recB) {
		t.Errorf("target 192.0.2.12 retired entities keyed on the shared engine id")
	}
}

// One device alone owning its engine id migrates it: the same_as alias from
// the new id to the old one is drawn, marked basis "rekey".
func TestMigration_UniqueLegacyEngineIDIsMigrated(t *testing.T) {
	reg := newPolledRegistry()
	reg.started = time.Now().Add(-time.Hour)
	c := &testClock{t: time.Now()}
	s, _ := newLegacyGuardSource(t, "192.0.2.11", reg, c.now)
	cli := legacyGuardClient("sw-a", []byte{0x00, 0x1b, 0x00, 0x11, 0x00, 0x01})

	sweepFor(s, c, cli, 1, time.Minute)
	obs := entity.Observation{}
	s.announceMigrations(&obs)
	if !sameAsToEngine(obs) {
		t.Fatalf("no same_as relation toward the legacy engine id")
	}
	if !rekeyBasisToEngine(obs) {
		t.Errorf("the same_as relation toward the legacy engine id does not carry basis %q", "rekey")
	}

	// A second sweep keeps the observation stable.
	sweepFor(s, c, cli, 1, time.Minute)
}

// While the registry warms up a declared migration is proposed but never
// armed; once the window is past, the proposal stands and the migration is
// armed on a later sweep.
func TestMigration_NotArmedWhileRegistryWarms(t *testing.T) {
	reg := newPolledRegistry()
	reg.warmupOverride = 5 * time.Minute
	c := &testClock{t: time.Now()}
	s, _ := newLegacyGuardSource(t, "192.0.2.11", reg, c.now)
	cli := legacyGuardClient("sw-a", []byte{0x00, 0x1b, 0x00, 0x11, 0x00, 0x01})

	c.t = c.t.Add(time.Minute)
	s.maybeSweep(cli, c.t)
	s.Observe()
	if len(s.migrations) != 0 {
		t.Fatalf("a migration was armed while the registry warms up")
	}
	obs := entity.Observation{}
	s.announceMigrations(&obs)
	if sameAsToEngine(obs) {
		t.Fatalf("a same_as relation was emitted while the registry warms up")
	}

	// Past the warm-up window the proposal stands and the migration arms.
	c.t = c.t.Add(reg.warmupOverride + time.Minute)
	s.maybeSweep(cli, c.t)
	s.Observe()
	obs = entity.Observation{}
	s.announceMigrations(&obs)
	if !sameAsToEngine(obs) {
		t.Fatalf("no same_as relation toward the legacy engine id after the warm-up window")
	}
}

// A fresh install never emitted the legacy spellings, so a declared
// migration would alias identities that never existed. The decision taken
// at the first start forbids arming any of them.
func TestMigration_NotOnAFreshInstall(t *testing.T) {
	t.Cleanup(entity.ResetIdentityMigrations)
	if _, err := entity.DecideIdentityMigrations(t.TempDir(), false); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}

	reg := newPolledRegistry()
	reg.started = time.Now().Add(-time.Hour)
	c := &testClock{t: time.Now()}
	s, rec := newLegacyGuardSource(t, "192.0.2.11", reg, c.now)
	cli := legacyGuardClient("sw-a", []byte{0x00, 0x1b, 0x00, 0x11, 0x00, 0x01})

	sweepFor(s, c, cli, 1, time.Minute)
	if len(s.migrations) != 0 {
		t.Fatalf("a migration was armed on a fresh install")
	}
	obs := entity.Observation{}
	s.announceMigrations(&obs)
	if sameAsToEngine(obs) {
		t.Errorf("a same_as relation toward the legacy engine id was emitted on a fresh install")
	}
	if hasEngineDeletes(rec) {
		t.Errorf("entities keyed on the legacy engine id were retired on a fresh install")
	}
}
