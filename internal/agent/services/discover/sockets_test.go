package discover

import (
	"reflect"
	"testing"
)

func socketsNameVisible(pid int32) (string, bool) {
	return "sshd", true
}

func socketsNameHidden(pid int32) (string, bool) {
	return "", false
}

func TestListenersFromRawVisibleProcess(t *testing.T) {
	got := listenersFromRaw([]rawConn{{Status: "LISTEN", IP: "0.0.0.0", Port: 22, Pid: 1}}, socketsNameVisible)
	want := []Listener{{Program: "sshd", ListenAddress: "0.0.0.0", Port: 22, Transport: "tcp", ProcessVisible: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestListenersFromRawHiddenProcess(t *testing.T) {
	got := listenersFromRaw([]rawConn{{Status: "LISTEN", IP: "127.0.0.1", Port: 5432, Pid: 2}}, socketsNameHidden)
	want := []Listener{{ListenAddress: "127.0.0.1", Port: 5432, Transport: "tcp", ProcessVisible: false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestListenersFromRawDropsNonListen(t *testing.T) {
	got := listenersFromRaw([]rawConn{{Status: "ESTABLISHED", IP: "1.2.3.4", Port: 80, Pid: 3}}, socketsNameVisible)
	if len(got) != 0 {
		t.Fatalf("expected no listeners, got %+v", got)
	}
}

func TestListenersFromRawDedupesByPort(t *testing.T) {
	in := []rawConn{
		{Status: "LISTEN", IP: "0.0.0.0", Port: 80, Pid: 4},
		{Status: "LISTEN", IP: "127.0.0.1", Port: 80, Pid: 5},
	}
	got := listenersFromRaw(in, socketsNameVisible)
	if len(got) != 1 || got[0].ListenAddress != "0.0.0.0" {
		t.Fatalf("expected first socket only, got %+v", got)
	}
}

func TestListenersFromRawCarriesFieldsAndOrder(t *testing.T) {
	in := []rawConn{
		{Status: "LISTEN", IP: "10.0.0.1", Port: 8080, Pid: 6},
		{Status: "LISTEN", IP: "::", Port: 443, Pid: 7},
	}
	got := listenersFromRaw(in, socketsNameVisible)
	want := []Listener{
		{Program: "sshd", ListenAddress: "10.0.0.1", Port: 8080, Transport: "tcp", ProcessVisible: true},
		{Program: "sshd", ListenAddress: "::", Port: 443, Transport: "tcp", ProcessVisible: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
