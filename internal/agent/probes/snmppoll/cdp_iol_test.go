package snmppoll

import (
	"testing"
	"time"
)

func TestSweepResolvesIOLLongCDPPortWithoutSelection(t *testing.T) {
	reg := newPolledRegistry()
	now := time.Now()
	s2 := newEntitySource(&config{Target: "192.0.2.42", TopologyInterval: 10 * time.Minute}, testLogger(t))
	s2.registry = reg
	s1 := newEntitySource(&config{Target: "192.0.2.41", TopologyInterval: 10 * time.Minute}, testLogger(t))
	s1.registry = reg

	walks2 := map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("iol-2")}},
		ifName:         {{OID: ifName + ".4", Value: []byte("Et0/3")}},
		ifDescr:        {{OID: ifDescr + ".4", Value: []byte("Ethernet0/3")}},
		ifOperStatus:   {{OID: ifOperStatus + ".4", Value: 1}},
	}
	walks1 := map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("iol-1")}},
		ifName:         {{OID: ifName + ".2", Value: []byte("Et0/1")}},
		ifDescr:        {{OID: ifDescr + ".2", Value: []byte("Ethernet0/1")}},
		ifOperStatus:   {{OID: ifOperStatus + ".2", Value: 1}},
		cdpCacheEntry: {
			{OID: cdpCacheEntry + ".6.2.1", Value: []byte("iol-2")},
			{OID: cdpCacheEntry + ".7.2.1", Value: []byte("Ethernet0/3")},
		},
	}
	s2.maybeSweep(&fakeClient{walkRawResult: walks2}, now)
	s1.maybeSweep(&fakeClient{walkRawResult: walks1}, now)

	obs, ok := s1.Observe()
	if !ok {
		t.Fatal("no observation after sweep")
	}
	found := false
	for _, rel := range obs.Relations {
		if rel.Type == relConnectedTo &&
			rel.FromID[idKeyInterfaceName] == "Et0/1" &&
			rel.ToID[idKeyInterfaceName] == "Et0/3" {
			found = true
		}
	}
	if !found {
		t.Errorf("no connected-to relation from Et0/1 to Et0/3; got %+v", obs.Relations)
	}
	if got := s1.CDPUnresolved(); got != 0 {
		t.Errorf("CDPUnresolved() = %d, want 0", got)
	}
}

func TestCDPResolveLongPortToShortIfNameWithoutDescr(t *testing.T) {
	cases := []struct {
		local  string // ifName
		remote string // cdpCacheDevicePort
	}{
		{"Et0/3", "Ethernet0/3"},
		{"Gi1/0/24", "GigabitEthernet1/0/24"},
		{"Te1/1/1", "TenGigabitEthernet1/1/1"},
	}
	for _, c := range cases {
		x := &cdpIndex{}
		now := time.Now()
		x.record(deviceIdentity{SysName: "sw"}, "dev", now.Add(time.Hour))
		x.recordPorts("dev", []ifaceRow{{Index: "4", Name: c.local}}, now.Add(time.Hour))
		_, port, ok := x.resolve(cdpNeighbor{DeviceID: "sw", Port: c.remote}, now)
		if !ok {
			t.Errorf("remote port %q did not resolve to %q", c.remote, c.local)
			continue
		}
		if port != c.local {
			t.Errorf("remote port %q resolved to %q, want %q", c.remote, port, c.local)
		}
	}
}

func TestCDPResolveAmbiguousShortKeyResolvesNothing(t *testing.T) {
	x := &cdpIndex{}
	now := time.Now()
	x.record(deviceIdentity{SysName: "sw"}, "dev", now.Add(time.Hour))
	x.recordPorts("dev", []ifaceRow{
		{Index: "4", Name: "Et0/3"},
		{Index: "9", Name: "Ethernet0/3"},
	}, now.Add(time.Hour))

	// Exact key, even uppercased, wins over the ambiguous short key.
	_, port, ok := x.resolve(cdpNeighbor{DeviceID: "sw", Port: "ETHERNET0/3"}, now)
	if !ok || port != "Ethernet0/3" {
		t.Errorf("exact key resolved to (%q, %v), want (\"Ethernet0/3\", true)", port, ok)
	}

	// No exact key for "Ethernet 0/3"; the abbreviated key "et0/3" is shared
	// by two distinct interfaces, so nothing resolves.
	if _, _, ok := x.resolve(cdpNeighbor{DeviceID: "sw", Port: "Ethernet 0/3"}, now); ok {
		t.Error("ambiguous abbreviated key resolved, want failure")
	}
}

func TestCDPPortKey(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Ethernet0/3", "et0/3"},
		{"Et0/3", "et0/3"},
		{"ETHERNET0/3", "et0/3"},
		{"Ethernet 0/3", "et0/3"},
		{"GigabitEthernet1/0/24", "gi1/0/24"},
		{"Gi1/0/24", "gi1/0/24"},
		{"TenGigabitEthernet1/1/1", "te1/1/1"},
		{"TwentyFiveGigE1/1", "twe1/1"},
		{"FortyGigabitEthernet1/1", "fo1/1"},
		{"HundredGige1/1", "hu1/1"},
		{"FastEthernet0/1", "fa0/1"},
		{"Port-channel1", "po1"},
		{"Tunnel5", "tu5"},
		{"Loopback0", "lo0"},
		{"Vlan10", "vl10"},
		{"Serial1/2", "se1/2"},
		{"Management0", "ma0"},
		{"Ethernetfoo", "ethernetfoo"}, // prefix not followed by a digit
	}
	for _, c := range cases {
		if got := cdpPortKey(c.in); got != c.want {
			t.Errorf("cdpPortKey(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCDPResolveSharedDescrResolvesNothing(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "srv-a"}, "srv-a", ttl)
	x.recordPorts("srv-a", []ifaceRow{
		{Index: "1", Name: "eno1", Descr: "Intel Ethernet Controller"},
		{Index: "2", Name: "eno2", Descr: "Intel Ethernet Controller"},
		{Index: "3", Name: "Gi0/1", Descr: "eno1"},
	}, ttl)

	if _, port, ok := x.resolve(cdpNeighbor{DeviceID: "srv-a", Port: "Intel Ethernet Controller"}, now); ok {
		t.Fatalf("a description two ports share resolved to %q, want nothing", port)
	}
	if _, port, ok := x.resolve(cdpNeighbor{DeviceID: "srv-a", Port: "eno1"}, now); !ok || port != "eno1" {
		t.Fatalf("ifName eno1 resolved to %q %v, want eno1 over another port's description", port, ok)
	}
}
