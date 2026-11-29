package snmppoll

import (
	"testing"
	"time"
)

func TestCDPResolveBySerialWhenNameAmbiguous(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "core-1", Serial: "FDO0000TEST"}, "core-1", ttl)
	x.record(deviceIdentity{SysName: "core-1"}, "core-1-shadow", ttl)
	x.recordPorts("core-1", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, ttl)

	id, port, ok := x.resolve(cdpNeighbor{DeviceID: "core-1(FDO0000TEST)", Port: "Gi1/0/1"}, now)
	if !ok || id != "core-1" || port != "Gi1/0/1" {
		t.Fatalf("resolve = %q %q %v, want core-1 Gi1/0/1 true", id, port, ok)
	}
}

func TestCDPResolveByName(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-a"}, "sw-a", ttl)
	x.recordPorts("sw-a", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, ttl)

	id, port, ok := x.resolve(cdpNeighbor{DeviceID: "sw-a", Port: "Gi1/0/1"}, now)
	if !ok || id != "sw-a" || port != "Gi1/0/1" {
		t.Fatalf("resolve = %q %q %v, want sw-a Gi1/0/1 true", id, port, ok)
	}
}

func TestCDPResolveByMgmtAddress(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-b", MgmtIP: "192.0.2.10"}, "sw-b", ttl)
	x.recordPorts("sw-b", []ifaceRow{{Index: "1", Name: "Gi1/0/2"}}, ttl)

	id, port, ok := x.resolve(cdpNeighbor{DeviceID: "other-host", MgmtIP: "192.0.2.10", Port: "Gi1/0/2"}, now)
	if !ok || id != "sw-b" || port != "Gi1/0/2" {
		t.Fatalf("resolve = %q %q %v, want sw-b Gi1/0/2 true", id, port, ok)
	}
}

func TestCDPResolveNameAndAddressDisagree(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-b"}, "d1", ttl)
	x.record(deviceIdentity{MgmtIP: "192.0.2.20"}, "d2", ttl)
	x.recordPorts("d1", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, ttl)
	x.recordPorts("d2", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, ttl)

	if _, _, ok := x.resolve(cdpNeighbor{DeviceID: "sw-b", MgmtIP: "192.0.2.20", Port: "Gi1/0/1"}, now); ok {
		t.Fatal("resolve succeeded, want failure on disagreeing keys")
	}
}

func TestCDPResolveAmbiguousNameNoSerial(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-b"}, "d1", ttl)
	x.record(deviceIdentity{SysName: "sw-b"}, "d2", ttl)

	if _, _, ok := x.resolve(cdpNeighbor{DeviceID: "sw-b", Port: "Gi1/0/1"}, now); ok {
		t.Fatal("resolve succeeded, want failure on ambiguous name")
	}
}

func TestCDPResolvePortViaDescr(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-a"}, "sw-a", ttl)
	x.recordPorts("sw-a", []ifaceRow{{Index: "1", Name: "Gi1/0/1", Descr: "GigabitEthernet1/0/1"}}, ttl)

	id, port, ok := x.resolve(cdpNeighbor{DeviceID: "sw-a", Port: "GigabitEthernet1/0/1"}, now)
	if !ok || id != "sw-a" || port != "Gi1/0/1" {
		t.Fatalf("resolve = %q %q %v, want sw-a Gi1/0/1 true", id, port, ok)
	}
}

func TestCDPResolveUnknownPort(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	ttl := now.Add(time.Hour)
	x.record(deviceIdentity{SysName: "sw-a"}, "sw-a", ttl)
	x.recordPorts("sw-a", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, ttl)

	if _, _, ok := x.resolve(cdpNeighbor{DeviceID: "sw-a", Port: "Te1/1/1"}, now); ok {
		t.Fatal("resolve succeeded, want failure on unknown port")
	}
}

func TestCDPResolveExpiredEntry(t *testing.T) {
	var x cdpIndex
	now := time.Now()
	x.record(deviceIdentity{SysName: "sw-a", Serial: "FDO0000TEST", MgmtIP: "192.0.2.10"}, "sw-a", now.Add(-time.Minute))
	x.recordPorts("sw-a", []ifaceRow{{Index: "1", Name: "Gi1/0/1"}}, now.Add(-time.Minute))

	if _, _, ok := x.resolve(cdpNeighbor{DeviceID: "sw-a", MgmtIP: "192.0.2.10", Port: "Gi1/0/1"}, now); ok {
		t.Fatal("resolve succeeded, want failure on expired entry")
	}
}
