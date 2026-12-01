package snmppoll

import "testing"

// A polled device keyed above its MAC no longer aliases its LLDP chassis
// MAC: no producer emits that key, so the consumer dropped the edge at
// every cycle, and no link targets it any more (lldp_links.go).
func TestNoChassisMACAliasIsEmitted(t *testing.T) {
	self := deviceIdentity{Serial: "FOC123", VendorPEN: "9", ChassisMAC: []byte{0x70, 0x10, 0x6f, 0x0d, 0x0e, 0x0f}}
	obs := buildObservationAs(resolveDeviceID(self), self, lldpTopology{}, nil, nil, nil, nil)
	for _, r := range obs.Relations {
		if r.Type == "same_as" {
			t.Fatalf("unexpected same_as %v -> %v %v", r.FromID, r.ToID, r.Attributes)
		}
	}
}
