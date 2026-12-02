package snmppoll

import (
	"fmt"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"senhub-agent.go/internal/agent/services/entity"
)

var testEngineID = []byte{0x80, 0x00, 0x63, 0xa2, 0x80, 0xdc, 0x68, 0x0c, 0x9e, 0x37, 0x2c}

const testEngineIDHex = "800063a280dc680c9e372c"

// The lab scenario: LLDP is turned on between two sweeps. The LLDP chassis
// MAC is a proof, never the polled device's identity, so the id does not
// move and the device is not re-keyed.
func TestIdentity_LLDPTurnedOnDoesNotChangeTheID(t *testing.T) {
	s, rec, c := newRekeyTestSourceWithClock(t)
	mk := func(lldp bool) *fakeClient {
		fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
			oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
			oidSysNameBase:      {{OID: oidSysName, Value: []byte("lab-sw")}},
			oidDot1dBaseBridgeBase: {
				{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}},
			},
			ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
		}}
		if lldp {
			fc.walkRawResult[lldpLocBase] = []snmpRawBind{
				{OID: lldpLocChassisIdSubtype, Type: gosnmp.Integer, Value: subtypeMacAddress},
				{OID: lldpLocChassisId, Type: gosnmp.OctetString, Value: []byte{0xAA, 0xBB, 0xCC, 0x00, 0x02, 0x00}},
			}
		}
		return fc
	}
	const want = "mac:00-1B-00-00-02-00"
	sweepFor(s, c, mk(false), 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id at sweep 1 = %q, want %q", s.DeviceID(), want)
	}
	sweepFor(s, c, mk(true), 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id once LLDP answers = %q, want %q: the LLDP chassis MAC is not the polled device's identity", s.DeviceID(), want)
	}
	obs, ok := s.Observe()
	if got := devicesIn(obs); !ok || len(got) != 1 || got[0] != want {
		t.Fatalf("devices = %v, want only %s", got, want)
	}
	for _, ev := range rec.events {
		if ev.Kind == entity.EntityDelete && ev.Entity != nil && ev.Entity.ID[idKeyNetworkDevice] == want {
			t.Errorf("the established id was retired as %q when LLDP came on", ev.DeleteReason)
		}
	}
}

// Without BRIDGE-MIB, the identity MAC is the lowest-numbered ethernet
// interface's ifPhysAddress — skipping locally administered and non-ethernet
// rows, and comparing ifIndex numerically (3 before 10).
func TestIdentity_RouterWithoutBridgeMIBUsesLowestEthernetMAC(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("rtr")}},
		ifType: {
			{OID: ifType + ".1", Value: 24}, // loopback
			{OID: ifType + ".2", Value: 6},
			{OID: ifType + ".3", Value: 6},
			{OID: ifType + ".10", Value: 6},
		},
		ifPhysAddr: {
			{OID: ifPhysAddr + ".2", Type: gosnmp.OctetString, Value: []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}}, // locally administered: skipped
			{OID: ifPhysAddr + ".3", Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x00, 0x03}},
			{OID: ifPhysAddr + ".10", Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x00, 0x0a}},
		},
	}}
	di := readSelfIdentity(fc, "192.0.2.1", lldpLocal{})
	if !di.identityComplete {
		t.Fatal("the identity read was marked incomplete")
	}
	if got := selfDeviceID(di); got != "mac:00-1B-00-00-00-03" {
		t.Errorf("id = %q, want the lowest ethernet MAC mac:00-1B-00-00-00-03", got)
	}
}

// Neither a bridge nor an ethernet interface: the id falls to the engine id.
func TestIdentity_NoEthernetFallsToEngine(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("rtr")}},
		ifType:              {{OID: ifType + ".1", Value: 24}},
		ifPhysAddr:          {{OID: ifPhysAddr + ".1", Type: gosnmp.OctetString, Value: []byte{}}},
	}}
	di := readSelfIdentity(fc, "192.0.2.1", lldpLocal{})
	if got, want := resolveDeviceID(di), "engine:"+testEngineIDHex; got != want {
		t.Errorf("id = %q, want %q", got, want)
	}
}

// A timeout on the bridge scalar and on the ifType column is an incomplete
// identity read: the established mac: id is kept, never replaced by the
// lower engine rung.
func TestIdentity_BridgeReadTimeoutKeepsTheEstablishedID(t *testing.T) {
	s, _, c := newRekeyTestSourceWithClock(t)
	full := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("sw")}},
		oidDot1dBaseBridgeBase: {
			{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}},
		},
		ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
	}}
	degraded := &failingWalkClient{full, map[string]bool{oidDot1dBaseBridgeBase: true, ifType: true, ifPhysAddr: true}}
	const want = "mac:00-1B-00-00-02-00"
	sweepFor(s, c, full, 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id at sweep 1 = %q, want %q", s.DeviceID(), want)
	}
	sweepFor(s, c, degraded, 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id after a timed-out identity read = %q, want %q kept", s.DeviceID(), want)
	}
	obs, ok := s.Observe()
	if got := devicesIn(obs); !ok || len(got) != 1 || got[0] != want {
		t.Fatalf("devices after the timeout = %v, want only %s", got, want)
	}
}

// A module swap changes the lowest interface's MAC; the engine id read is
// unchanged, so the established mac: id is kept.
func TestIdentity_ModuleSwapKeepsTheID(t *testing.T) {
	s, _, c := newRekeyTestSourceWithClock(t)
	mk := func(lowest []byte) *fakeClient {
		return &fakeClient{walkRawResult: map[string][]snmpRawBind{
			oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
			oidSysNameBase:      {{OID: oidSysName, Value: []byte("sw")}},
			ifType: {
				{OID: ifType + ".1", Value: 6},
				{OID: ifType + ".2", Value: 6},
			},
			ifPhysAddr: {
				{OID: ifPhysAddr + ".1", Type: gosnmp.OctetString, Value: lowest},
				{OID: ifPhysAddr + ".2", Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x00, 0x99}},
			},
			ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
		}}
	}
	const want = "mac:00-1B-00-00-00-03"
	sweepFor(s, c, mk([]byte{0x00, 0x1b, 0x00, 0x00, 0x00, 0x03}), 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id at sweep 1 = %q, want %q", s.DeviceID(), want)
	}
	sweepFor(s, c, mk([]byte{0x00, 0x1b, 0x00, 0x00, 0x00, 0x33}), 1, time.Minute)
	if s.DeviceID() != want {
		t.Fatalf("id after the module swap = %q, want %q kept", s.DeviceID(), want)
	}
	obs, ok := s.Observe()
	if got := devicesIn(obs); !ok || len(got) != 1 || got[0] != want {
		t.Fatalf("devices after the module swap = %v (ok=%v), want only %s", got, ok, want)
	}
}

// A device 0.7.2 keyed by its engine id (no LLDP) now resolves to its bridge
// MAC: the first observation cycle carries the same_as alias, no delete;
// the following cycles retire the old id's entities as rekeyed.
func TestIdentity_MigrationFrom072AnnouncesSameAsThenRetires(t *testing.T) {
	s, rec, c := newRekeyTestSourceWithClock(t)
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: testEngineID}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("mig-sw")}},
		oidDot1dBaseBridgeBase: {
			{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}},
		},
		ifName: {{OID: ifName + ".1", Value: []byte("GE1/0/1")}},
	}}
	const newID = "mac:00-1B-00-00-02-00"
	const legacyID = "engine:" + testEngineIDHex

	c.t = c.t.Add(time.Minute)
	s.maybeSweep(fc, c.t)
	if s.DeviceID() != newID {
		t.Fatalf("id = %q, want %q", s.DeviceID(), newID)
	}
	obs, ok := s.Observe()
	if !ok {
		t.Fatal("no observation on the first cycle")
	}
	var rel *entity.Relation
	for i := range obs.Relations {
		if obs.Relations[i].Type == entity.RelSameAs {
			rel = &obs.Relations[i]
		}
	}
	if rel == nil {
		t.Fatal("the first observation carries no same_as relation")
	}
	if from := fmt.Sprint(rel.FromID[idKeyNetworkDevice]); from != newID {
		t.Errorf("same_as from %q, want %q", from, newID)
	}
	if to := fmt.Sprint(rel.ToID[idKeyNetworkDevice]); to != legacyID {
		t.Errorf("same_as to %q, want %q", to, legacyID)
	}
	if rel.Attributes["toise.relationship.basis"] != "rekey" {
		t.Errorf("same_as basis = %v, want rekey", rel.Attributes["toise.relationship.basis"])
	}
	for _, ev := range rec.events {
		if ev.Kind == entity.EntityDelete {
			t.Errorf("a delete was published on the first cycle: %v (reason %q)", ev.Entity.ID, ev.DeleteReason)
		}
	}
	for i := 0; i < entity.RekeyAnnounceCycles+2; i++ {
		s.Observe()
	}
	if got := rec.retiredOwnedBy(t, legacyID); len(got) == 0 {
		t.Errorf("the entities the engine id owned were not retired as rekeyed")
	}
}

func TestIdentity_UsableIdentityMAC(t *testing.T) {
	cases := []struct {
		name string
		mac  []byte
		want bool
	}{
		{"six-byte unicast", []byte{0x00, 0x1b, 0x00, 0x00, 0x02, 0x00}, true},
		{"all zero", make([]byte, 6), false},
		{"broadcast", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, false},
		{"multicast", []byte{0x01, 0x1b, 0x00, 0x00, 0x02, 0x00}, false},
		{"locally administered", []byte{0x02, 0x1b, 0x00, 0x00, 0x02, 0x00}, false},
		{"five bytes", []byte{0x00, 0x1b, 0x00, 0x00, 0x02}, false},
		{"empty", nil, false},
	}
	for _, tc := range cases {
		if got := usableIdentityMAC(tc.mac); got != tc.want {
			t.Errorf("%s: usableIdentityMAC = %v, want %v", tc.name, got, tc.want)
		}
	}
}
