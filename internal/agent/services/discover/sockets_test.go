package discover

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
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
	want := []Listener{{ListenAddress: "127.0.0.1", Port: 5432, Transport: "tcp", ProcessVisible: false, LocalOnly: true}}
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

func TestListenersFromRawSanitizesProcessName(t *testing.T) {
	nameFn := func(int32) (string, bool) { return "evil\x1b[2K\nsshd", true }
	got := listenersFromRaw([]rawConn{{Status: "LISTEN", IP: "0.0.0.0", Port: 22, Pid: 1}}, nameFn)
	if len(got) != 1 {
		t.Fatalf("got %d listeners, want 1", len(got))
	}
	p := got[0].Program
	if strings.ContainsAny(p, "\x1b\n\r\t") {
		t.Errorf("Program still carries control characters: %q", p)
	}
	if p != "evil?[2K?sshd" {
		t.Errorf("Program = %q, want %q", p, "evil?[2K?sshd")
	}
}

func TestListenersFromRawLocalOnly(t *testing.T) {
	in := []rawConn{
		{Status: "LISTEN", IP: "127.0.0.1", Port: 1, Pid: 1},
		{Status: "LISTEN", IP: "::1", Port: 2, Pid: 1},
		{Status: "LISTEN", IP: "0.0.0.0", Port: 3, Pid: 1},
		{Status: "LISTEN", IP: "10.0.0.1", Port: 4, Pid: 1},
	}
	got := listenersFromRaw(in, socketsNameVisible)
	want := map[uint32]bool{1: true, 2: true, 3: false, 4: false}
	for _, l := range got {
		if l.LocalOnly != want[l.Port] {
			t.Errorf("port %d LocalOnly = %v, want %v", l.Port, l.LocalOnly, want[l.Port])
		}
	}
}

func TestListenersFromRawExposedPortNotReportedLocal(t *testing.T) {
	// A service listening on both loopback and a routable address is exposed,
	// regardless of enumeration order; the entry must say so and show the
	// exposed address, never hide behind the loopback socket.
	cases := []struct {
		name  string
		conns []rawConn
	}{
		{"loopback first", []rawConn{
			{Status: "LISTEN", IP: "127.0.0.1", Port: 443, Pid: 1},
			{Status: "LISTEN", IP: "0.0.0.0", Port: 443, Pid: 1},
		}},
		{"exposed first", []rawConn{
			{Status: "LISTEN", IP: "0.0.0.0", Port: 443, Pid: 1},
			{Status: "LISTEN", IP: "127.0.0.1", Port: 443, Pid: 1},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := listenersFromRaw(tc.conns, socketsNameVisible)
			if len(got) != 1 {
				t.Fatalf("got %d listeners, want 1", len(got))
			}
			if got[0].LocalOnly {
				t.Errorf("port 443 reported LocalOnly, but it is exposed")
			}
			if got[0].ListenAddress != "0.0.0.0" {
				t.Errorf("ListenAddress = %q, want the exposed 0.0.0.0", got[0].ListenAddress)
			}
		})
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

func TestSanitizeFieldTruncatesAtRuneBoundary(t *testing.T) {
	in := strings.Repeat("世", 100)
	got := sanitizeField(in)

	if !utf8.ValidString(got) {
		t.Fatalf("sanitizeField returned invalid UTF-8: %q", got)
	}
	if n := utf8.RuneCountInString(got); n != 65 {
		t.Errorf("rune count: got %d, want 65", n)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("result does not end with ellipsis: got %q", got)
	}

	if got := sanitizeField("nginx"); got != "nginx" {
		t.Errorf("sanitizeField(short printable): got %q, want %q", got, "nginx")
	}
}

func TestListenersFromRawTrailingLoopbackKeepsExposed(t *testing.T) {
	conns := []rawConn{
		{Status: "LISTEN", IP: "127.0.0.1", Port: 443, Pid: 1},
		{Status: "LISTEN", IP: "0.0.0.0", Port: 443, Pid: 1},
		{Status: "LISTEN", IP: "127.0.0.1", Port: 443, Pid: 1},
	}

	got := listenersFromRaw(conns, socketsNameVisible)

	if len(got) != 1 {
		t.Fatalf("listener count: got %d, want 1", len(got))
	}
	if got[0].LocalOnly {
		t.Errorf("LocalOnly: got true, want false")
	}
	if got[0].ListenAddress != "0.0.0.0" {
		t.Errorf("ListenAddress: got %q, want %q", got[0].ListenAddress, "0.0.0.0")
	}
}

func TestIsLoopback(t *testing.T) {
	tests := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"0.0.0.0", false},
		{"10.0.0.1", false},
		{"", false},
		{"pas-une-ip", false},
	}

	for _, tt := range tests {
		if got := isLoopback(tt.addr); got != tt.want {
			t.Errorf("isLoopback(%q): got %v, want %v", tt.addr, got, tt.want)
		}
	}
}
