package snmppoll

import (
	"fmt"
	"strings"

	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/entity/operstate"
	"senhub-agent.go/internal/agent/services/snmpcore"
)

// IF-MIB interface inventory (entity rail): the device's ports as
// network.interface entities. ifName (ifXTable) is the port identity component;
// ifOperStatus (ifTable) and ifHighSpeed (ifXTable) are descriptive.
const (
	ifName       = "1.3.6.1.2.1.31.1.1.1.1"  // ifXTable: textual port name (Gi0/1)
	ifHighSpeed  = "1.3.6.1.2.1.31.1.1.1.15" // ifXTable: speed in Mbit/s
	ifOperStatus = "1.3.6.1.2.1.2.2.1.8"     // ifTable: IF-MIB OperStatus enum
	ifType       = "1.3.6.1.2.1.2.2.1.3"     // ifTable: IANAifType
	ifMtu        = "1.3.6.1.2.1.2.2.1.4"     // ifTable: ifMtu (octets)
	ifPhysAddr   = "1.3.6.1.2.1.2.2.1.6"     // ifTable: ifPhysAddress (MAC)
	dot3Duplex   = "1.3.6.1.2.1.10.7.2.1.19" // EtherLike-MIB: dot3StatsDuplexStatus

	ifOperUp             = 1
	ifOperDown           = 2
	ifOperTesting        = 3
	ifOperDormant        = 5
	ifOperNotPresent     = 6
	ifOperLowerLayerDown = 7
)

// ifaceRow is one decoded interface (only the fields the entity rail uses).
type ifaceRow struct {
	Index      string
	Name       string
	OperStatus int    // raw IF-MIB enum (0 when unread)
	SpeedMbps  int64  // ifHighSpeed (Mbit/s); 0 when unread
	Mac        string // ifPhysAddress in entity.CanonicalMAC form (AA-BB-CC-DD-EE-FF); "" when unread
	Mtu        int64  // ifMtu (octets); 0 when unread
	IfType     int    // IANAifType; 0 when unread
	Duplex     int    // dot3StatsDuplexStatus (1=unknown,2=half,3=full); 0 when unread
	Descr      string // ifDescr; "" when unread

	// Read only when an interface selection is configured.
	AdminStatus int // ifAdminStatus raw enum; 0 when unread
}

// collectInterfaces walks the interface name/status/speed columns. ifName is
// the only required walk (it carries the identity); status, speed, ifDescr and
// the descriptive columns are best-effort so a device that omits ifXTable
// speed still yields named ports. The second result names the optional walks
// that failed, for the caller to log.
func collectInterfaces(client snmpClient) ([]ifaceRow, []string, error) {
	nameBinds, err := client.WalkRaw(ifName)
	if err != nil {
		return nil, nil, fmt.Errorf("ifName walk: %w", err)
	}
	var skipped []string
	optional := func(name, oid string) []snmpRawBind {
		binds, err := client.WalkRaw(oid)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", name, err))
			return nil
		}
		return binds
	}
	speedBinds := optional("ifHighSpeed", ifHighSpeed)
	operBinds := optional("ifOperStatus", ifOperStatus)
	typeBinds := optional("ifType", ifType)
	mtuBinds := optional("ifMtu", ifMtu)
	macBinds := optional("ifPhysAddress", ifPhysAddr)
	duplexBinds := optional("dot3StatsDuplexStatus", dot3Duplex)
	descrBinds := optional("ifDescr", ifDescr)
	return parseInterfaces(nameBinds, speedBinds, operBinds, typeBinds, mtuBinds, macBinds, duplexBinds, descrBinds), skipped, nil
}

func parseInterfaces(nameBinds, speedBinds, operBinds, typeBinds, mtuBinds, macBinds, duplexBinds, descrBinds []snmpRawBind) []ifaceRow {
	rows := map[string]*ifaceRow{}
	var order []string

	for _, b := range nameBinds {
		idx, ok := strings.CutPrefix(b.OID, ifName+".")
		if !ok {
			continue
		}
		name := snmpcore.OctetText(snmpcore.AsBytes(b.Value))
		if name == "" {
			continue
		}
		r := rows[idx]
		if r == nil {
			r = &ifaceRow{Index: idx}
			rows[idx] = r
			order = append(order, idx)
		}
		r.Name = name
	}
	for _, b := range descrBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifDescr+"."); ok {
			if r := rows[idx]; r != nil {
				r.Descr = snmpcore.OctetText(snmpcore.AsBytes(b.Value))
			}
		}
	}
	for _, b := range speedBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifHighSpeed+"."); ok {
			if r := rows[idx]; r != nil {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					r.SpeedMbps = int64(v)
				}
			}
		}
	}
	for _, b := range operBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifOperStatus+"."); ok {
			if r := rows[idx]; r != nil {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					r.OperStatus = v
				}
			}
		}
	}
	for _, b := range typeBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifType+"."); ok {
			if r := rows[idx]; r != nil {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					r.IfType = v
				}
			}
		}
	}
	for _, b := range mtuBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifMtu+"."); ok {
			if r := rows[idx]; r != nil {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					r.Mtu = int64(v)
				}
			}
		}
	}
	for _, b := range macBinds {
		if idx, ok := strings.CutPrefix(b.OID, ifPhysAddr+"."); ok {
			if r := rows[idx]; r != nil {
				r.Mac = macString(snmpcore.AsBytes(b.Value))
			}
		}
	}
	for _, b := range duplexBinds {
		if idx, ok := strings.CutPrefix(b.OID, dot3Duplex+"."); ok {
			if r := rows[idx]; r != nil {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					r.Duplex = v
				}
			}
		}
	}

	out := make([]ifaceRow, 0, len(order))
	for _, idx := range order {
		out = append(out, *rows[idx])
	}
	return out
}

// operStateName maps the IF-MIB ifOperStatus enum to the oper_state state-key
// value via the shared operstate table. ok=false means the raw value is
// outside the closed vocabulary, so the caller must OMIT the attribute
// (absence is distinct from "unknown"). notPresent is still filtered
// upstream (the interface is not emitted), but the table knows it.
func operStateName(v int) (string, bool) {
	return operstate.FromIFMIB(v)
}

// macString formats ifPhysAddress octets in the canonical MAC form
// (entity.CanonicalMAC). An empty or all-zero address yields "" — many
// virtual and loopback ports report 6 zero bytes, which is not a usable
// identity.
func macString(b []byte) string {
	for _, c := range b {
		if c != 0 {
			return entity.CanonicalMAC(b)
		}
	}
	return ""
}

// ifTypeName maps the IANAifType enum to the frozen interface.type vocabulary
// (physical/virtual/wireless/loopback), matching the host interface path
// (hostiface). Unmapped types yield "" so the attribute is omitted rather than
// guessed.
func ifTypeName(v int) string {
	switch v {
	case 6, 7, 62, 69, 117: // ethernetCsmacd, iso88023, fastEther(FX), gigabitEthernet
		return "physical"
	case 24: // softwareLoopback
		return "loopback"
	case 71: // ieee80211
		return "wireless"
	case 53, 131, 135, 136, 150, 161: // propVirtual, tunnel, l2/l3 vlan, mplsTunnel, ieee8023adLag
		return "virtual"
	default:
		return ""
	}
}

// duplexName maps dot3StatsDuplexStatus (EtherLike-MIB) to the frozen duplex
// vocabulary (full/half/unknown), matching the host interface path.
func duplexName(v int) string {
	switch v {
	case 2:
		return "half"
	case 3:
		return "full"
	case 1:
		return "unknown"
	default:
		return ""
	}
}
