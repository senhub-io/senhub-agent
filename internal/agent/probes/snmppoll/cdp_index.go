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

// recordPorts replaces the port-name table of a device.
func (x *cdpIndex) recordPorts(deviceID string, ifaces []ifaceRow, expires time.Time) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ports == nil {
		x.ports = make(map[string]map[string]string)
	}
	if x.portsUntil == nil {
		x.portsUntil = make(map[string]time.Time)
	}
	// Drop expired port tables on the way.
	names := make(map[string]string)
	for _, ifc := range ifaces {
		if ifc.Name == "" {
			continue
		}
		names[strings.ToLower(ifc.Name)] = ifc.Name
		if ifc.Descr != "" {
			key := strings.ToLower(ifc.Descr)
			if _, ok := names[key]; !ok {
				names[key] = ifc.Name
			}
		}
	}
	x.ports[deviceID] = names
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

// resolvePort looks the neighbour's remote port up in a device's port table.
func (x *cdpIndex) resolvePort(deviceID string, n cdpNeighbor, now time.Time) (string, string, bool) {
	until, ok := x.portsUntil[deviceID]
	if !ok || !until.After(now) {
		return "", "", false
	}
	ifName, ok := x.ports[deviceID][strings.ToLower(strings.TrimSpace(n.Port))]
	if !ok {
		return "", "", false
	}
	return deviceID, ifName, true
}
