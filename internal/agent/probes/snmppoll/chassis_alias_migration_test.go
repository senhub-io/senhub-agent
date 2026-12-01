package snmppoll

import (
	"fmt"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"senhub-agent.go/internal/agent/services/entity"
)

func TestChassisAlias_SuspendedForAMigratedKey(t *testing.T) {
	entity.ResetIdentityMigrations()
	t.Cleanup(entity.ResetIdentityMigrations)

	la := []byte{0xAA, 0xBB, 0xCC, 0x00, 0x04, 0x00}
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSnmpEngineIDBase:    {{OID: oidSnmpEngineID, Value: []byte{0x80, 0, 0, 9, 3, 0, 0xAA, 0xBB, 0xCC, 0, 4, 0}}},
		oidSysNameBase:         {{OID: oidSysName, Value: []byte("R2.virl.info")}},
		oidDot1dBaseBridgeBase: {{OID: oidDot1dBaseBridgeAddress, Type: gosnmp.OctetString, Value: la}},
		ifType:                 {{OID: ifType + ".1", Value: 6}},
		ifPhysAddr:             {{OID: ifPhysAddr + ".1", Type: gosnmp.OctetString, Value: la}},
		ifName:                 {{OID: ifName + ".1", Value: []byte("Et0/0")}},
		lldpLocBase: {
			{OID: lldpLocChassisIdSubtype, Type: gosnmp.Integer, Value: subtypeMacAddress},
			{OID: lldpLocChassisId, Type: gosnmp.OctetString, Value: la},
		},
	}}

	s, rec, c := newRekeyTestSourceWithClock(t)

	const oldKey = "mac:AA-BB-CC-00-04-00"
	var sawLldpChassisAlias bool
	var sawRekeySameAs int
	var sawRekeyedDelete int

	for i := 0; i < 6; i++ {
		c.t = c.t.Add(time.Minute)
		s.maybeSweep(fc, c.t)
		obs, _ := s.Observe()

		for _, rel := range obs.Relations {
			if rel.Type != entity.RelSameAs {
				continue
			}
			if fmt.Sprint(rel.ToID[idKeyNetworkDevice]) != oldKey {
				continue
			}
			switch rel.Attributes["toise.relationship.basis"] {
			case "lldp_chassis":
				sawLldpChassisAlias = true
			case "rekey":
				sawRekeySameAs++
			}
		}
		for _, ev := range rec.events {
			if ev.Kind == entity.EntityDelete &&
				ev.DeleteReason == entity.ReasonRekeyed &&
				ev.Entity != nil && fmt.Sprint(ev.Entity.ID[idKeyNetworkDevice]) == oldKey {
				sawRekeyedDelete++
			}
		}
	}

	if sawLldpChassisAlias {
		t.Errorf("same_as lldp_chassis toward %s still observed while migration is armed", oldKey)
	}
	if sawRekeySameAs == 0 {
		t.Errorf("no same_as rekey relation toward %s observed at cycle 0", oldKey)
	}
	if sawRekeyedDelete == 0 {
		t.Errorf("no rekeyed delete of %s observed", oldKey)
	}
}
