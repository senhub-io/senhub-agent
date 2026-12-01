package snmppoll

import (
	"strings"
	"sync"
	"time"
)

// cdpIndex lets a CDP neighbour, which carries no chassis MAC, resolve to a
// device another sweep polled: by serial, sysName or management address,
// and its port by the polled device's interface names. Every key keeps the
// set of devices it named, so an ambiguous key resolves nothing.
type cdpIndex struct {
	mu         sync.Mutex
	serials    map[string]map[string]time.Time // UPPER(serial) → device id → expiry
	names      map[string]map[string]time.Time // lower(trim(sysName)) → device id → expiry
	mgmt       map[string]map[string]time.Time // canonIP(mgmt) → device id → expiry
	ports      map[string]map[string]string    // device id → lower(ifName or ifDescr) → ifName
	shortPorts map[string]map[string]string    // device id → cdpPortKey(ifName or ifDescr) → ifName
	shortAmbig map[string]map[string]bool      // device id → cdpPortKey → ambiguous (two different ports)
	portsUntil map[string]time.Time            // device id → expiry of its port names
}

// purgeIds drops expired device entries from a key → ids map.
func purgeIds(m map[string]map[string]time.Time, now time.Time) {
	for key, ids := range m {
		for id, exp := range ids {
			if !exp.After(now) {
				delete(ids, id)
			}
		}
		if len(ids) == 0 {
			delete(m, key)
		}
	}
}

// liveIds returns the device ids under key that have not expired.
func liveIds(ids map[string]time.Time, now time.Time) []string {
	var out []string
	for id, exp := range ids {
		if exp.After(now) {
			out = append(out, id)
		}
	}
	return out
}

// normName lowercases a host name and strips spaces.
func normName(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), " ", "")
}

// splitCDPDeviceID splits a Nexus-style "name(SERIAL)" device id.
func splitCDPDeviceID(id string) (name, serial string) {
	if strings.HasSuffix(id, ")") {
		if i := strings.LastIndex(id, "("); i >= 0 {
			return id[:i], strings.ToUpper(id[i+1 : len(id)-1])
		}
	}
	return id, ""
}

// cdpPortPrefixes maps long Cisco port-name prefixes to their short forms,
// ordered longest first so a prefix that contains another (gigabitethernet
// vs ethernet) is tried before the shorter one.
var cdpPortPrefixes = []struct{ long, short string }{
	{"tengigabitethernet", "te"},
	{"twentyfivegige", "twe"},
	{"fortygigabitethernet", "fo"},
	{"hundredgige", "hu"},
	{"gigabitethernet", "gi"},
	{"fastethernet", "fa"},
	{"ethernet", "et"},
	{"port-channel", "po"},
	{"tunnel", "tu"},
	{"loopback", "lo"},
	{"vlan", "vl"},
	{"serial", "se"},
	{"management", "ma"},
}

// cdpPortKey reduces a port name to the key CDP neighbours can be matched on:
// lowercased, spaces stripped, and a long Cisco prefix replaced by its
// abbreviation when a digit follows it ("Ethernet0/3" and "Et0/3" both give
// "et0/3"). A prefix not followed by a digit ("Ethernetfoo") is left alone.
func cdpPortKey(s string) string {
	s = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), " ", "")
	for _, p := range cdpPortPrefixes {
		if rest, ok := strings.CutPrefix(s, p.long); ok && rest != "" && rest[0] >= '0' && rest[0] <= '9' {
			return p.short + rest
		}
	}
	return s
}

// record indexes a polled device's identity keys.
func (x *cdpIndex) record(self deviceIdentity, deviceID string, expires time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.serials == nil {
		x.serials = make(map[string]map[string]time.Time)
	}
	if x.names == nil {
		x.names = make(map[string]map[string]time.Time)
	}
	if x.mgmt == nil {
		x.mgmt = make(map[string]map[string]time.Time)
	}

	for _, s := range append([]string{self.Serial}, self.ChassisSerials...) {
		if up := strings.ToUpper(s); up != "" {
			if x.serials[up] == nil {
				x.serials[up] = make(map[string]time.Time)
			}
			x.serials[up][deviceID] = expires
		}
	}
	if nm := normName(self.SysName); nm != "" {
		if x.names[nm] == nil {
			x.names[nm] = make(map[string]time.Time)
		}
		x.names[nm][deviceID] = expires
	}
	if ip := canonIP(self.MgmtIP); ip != "" {
		if x.mgmt[ip] == nil {
			x.mgmt[ip] = make(map[string]time.Time)
		}
		x.mgmt[ip][deviceID] = expires
	}
}

// recordPorts replaces the port-name table of a device. Each ifName and
// ifDescr is indexed twice: by its exact lowercased key, and by its
// abbreviated cdpPortKey. When two different interfaces of the same device
// share an abbreviated key, that key is marked ambiguous and resolves
// nothing — an ambiguous match is never chosen at random.
func (x *cdpIndex) recordPorts(deviceID string, ifaces []ifaceRow, expires time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ports == nil {
		x.ports = make(map[string]map[string]string)
	}
	if x.shortPorts == nil {
		x.shortPorts = make(map[string]map[string]string)
	}
	if x.shortAmbig == nil {
		x.shortAmbig = make(map[string]map[string]bool)
	}
	if x.portsUntil == nil {
		x.portsUntil = make(map[string]time.Time)
	}
	// Drop expired port tables on the way.
	names := make(map[string]string)
	shorts := make(map[string]string)
	ambiguous := make(map[string]bool)
	addShort := func(key, name string) {
		if key == "" || ambiguous[key] {
			return
		}
		if prev, ok := shorts[key]; ok && prev != name {
			ambiguous[key] = true
			return
		}
		shorts[key] = name
	}
	// An ifName always wins its exact key; an ifDescr fills a key no ifName
	// holds, and one two different ports share resolves nothing.
	descrs := make(map[string]string)
	for _, ifc := range ifaces {
		if ifc.Name == "" {
			continue
		}
		names[strings.ToLower(ifc.Name)] = ifc.Name
		addShort(cdpPortKey(ifc.Name), ifc.Name)
		if ifc.Descr != "" {
			key := strings.ToLower(ifc.Descr)
			if prev, ok := descrs[key]; ok && prev != ifc.Name {
				descrs[key] = ""
			} else if !ok {
				descrs[key] = ifc.Name
			}
			addShort(cdpPortKey(ifc.Descr), ifc.Name)
		}
	}
	for key, name := range descrs {
		if _, isName := names[key]; !isName && name != "" {
			names[key] = name
		}
	}
	x.ports[deviceID] = names
	x.shortPorts[deviceID] = shorts
	x.shortAmbig[deviceID] = ambiguous
	x.portsUntil[deviceID] = expires
}

// resolve maps a CDP neighbour to a polled device and one of its interface
// names, or reports failure.
func (x *cdpIndex) resolve(n cdpNeighbor, now time.Time) (string, string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	purgeIds(x.serials, now)
	purgeIds(x.names, now)
	purgeIds(x.mgmt, now)
	for id, until := range x.portsUntil {
		if !until.After(now) {
			delete(x.portsUntil, id)
			delete(x.ports, id)
			delete(x.shortPorts, id)
			delete(x.shortAmbig, id)
		}
	}

	nameKey, serialKey := splitCDPDeviceID(n.DeviceID)
	nameKey = normName(nameKey)
	mgmtKey := canonIP(n.MgmtIP)

	type keySet struct {
		key string
		ids []string
	}
	var sets []keySet
	if serialKey != "" {
		sets = append(sets, keySet{serialKey, liveIds(x.serials[serialKey], now)})
	}
	if nameKey != "" {
		sets = append(sets, keySet{nameKey, liveIds(x.names[nameKey], now)})
	}
	if mgmtKey != "" {
		sets = append(sets, keySet{mgmtKey, liveIds(x.mgmt[mgmtKey], now)})
	}

	// A serial naming exactly one device wins outright.
	for _, s := range sets {
		if s.key == serialKey && len(s.ids) == 1 {
			return x.resolvePort(s.ids[0], n, now)
		}
	}

	// Otherwise every key that names anything must name exactly one device,
	// and all of them must agree.
	candidate := ""
	for _, s := range sets {
		if len(s.ids) == 0 {
			continue
		}
		if len(s.ids) != 1 {
			return "", "", false
		}
		if candidate == "" {
			candidate = s.ids[0]
		} else if candidate != s.ids[0] {
			return "", "", false
		}
	}
	if candidate == "" {
		return "", "", false
	}
	return x.resolvePort(candidate, n, now)
}

// resolvePort looks the neighbour's remote port up in a device's port tables.
// The lock is already held by resolve.
func (x *cdpIndex) resolvePort(deviceID string, n cdpNeighbor, now time.Time) (string, string, bool) {
	ifName, ok := x.portForLocked(deviceID, n.Port, now)
	if !ok {
		return "", "", false
	}
	return deviceID, ifName, true
}

// portFor looks a port name up in a device's port tables, taking the lock
// itself; LLDP resolution uses it outside resolve.
func (x *cdpIndex) portFor(deviceID, port string, now time.Time) (string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.portForLocked(deviceID, port, now)
}

// hasPorts reports whether a fresh, non-empty port table is held for the
// device. An empty table is a walk that returned nothing, not a device
// without ports, so it counts as unread.
func (x *cdpIndex) hasPorts(deviceID string, now time.Time) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	until, ok := x.portsUntil[deviceID]
	return ok && until.After(now) && len(x.ports[deviceID]) > 0
}

// portForLocked looks a port name up in a device's port tables: first by
// exact lowercased name, then by abbreviated key. An abbreviated key shared
// by two different interfaces of the device resolves nothing.
func (x *cdpIndex) portForLocked(deviceID, port string, now time.Time) (string, bool) {
	until, ok := x.portsUntil[deviceID]
	if !ok || !until.After(now) {
		return "", false
	}
	if ifName, ok := x.ports[deviceID][strings.ToLower(strings.TrimSpace(port))]; ok {
		return ifName, true
	}
	key := cdpPortKey(port)
	if x.shortAmbig[deviceID][key] {
		return "", false
	}
	if ifName, ok := x.shortPorts[deviceID][key]; ok {
		return ifName, true
	}
	return "", false
}
