package app

import (
	"errors"
	"net"
	"runtime"
	"strings"
	"testing"

	gnet "github.com/shirou/gopsutil/v3/net"
)

func TestListenerCovers(t *testing.T) {
	tests := []struct {
		name        string
		bindAddress string
		listener    string
		want        bool
	}{
		{name: "same IPv4 address", bindAddress: "127.0.0.1", listener: "127.0.0.1", want: true},
		{name: "IPv4 wildcard", bindAddress: "127.0.0.1", listener: "0.0.0.0", want: true},
		{name: "IPv6 wildcard", bindAddress: "127.0.0.1", listener: "::", want: true},
		{name: "empty listener", bindAddress: "127.0.0.1", listener: "", want: true},
		{name: "different IPv4 address", bindAddress: "127.0.0.1", listener: "192.0.2.10", want: false},
		{name: "IPv6 loopback", bindAddress: "127.0.0.1", listener: "::1", want: false},
		{name: "invalid listener", bindAddress: "127.0.0.1", listener: "bad", want: false},
		{name: "wildcard bind address", bindAddress: "0.0.0.0", listener: "192.0.2.10", want: true},
		{name: "invalid bind address", bindAddress: "bad", listener: "0.0.0.0", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listenerCovers(tt.listener, tt.bindAddress); got != tt.want {
				t.Errorf("listenerCovers(%q, %q) = %t, want %t", tt.listener, tt.bindAddress, got, tt.want)
			}
		})
	}
}

func TestCheckPortWithListeners(t *testing.T) {
	bindFailure := errors.New("bind failure")
	listFailure := errors.New("list failure")

	tests := []struct {
		name        string
		bindErr     error
		connections []gnet.ConnectionStat
		listErr     error
		wantErr     string
		wantNotes   string
	}{
		{
			name: "free port with unrelated listener",
			connections: []gnet.ConnectionStat{
				{Status: "LISTEN", Laddr: gnet.Addr{IP: "192.0.2.10", Port: 8081}},
			},
		},
		{
			name: "IPv4 wildcard listener",
			connections: []gnet.ConnectionStat{
				{Status: "LISTEN", Laddr: gnet.Addr{IP: "0.0.0.0", Port: 8080}},
			},
			wantErr: "0.0.0.0:8080",
		},
		{
			name: "IPv6 wildcard listener",
			connections: []gnet.ConnectionStat{
				{Status: "LISTEN", Laddr: gnet.Addr{IP: "::", Port: 8080}},
			},
			wantErr: "[::]:8080",
		},
		{
			name: "established connection on local port",
			connections: []gnet.ConnectionStat{
				{Status: "ESTABLISHED", Laddr: gnet.Addr{IP: "127.0.0.1", Port: 8080}},
			},
		},
		{
			name:    "bind error",
			bindErr: bindFailure,
		},
		{
			name:      "list error",
			listErr:   listFailure,
			wantNotes: "could not be read",
		},
		{
			name:      "empty list",
			wantNotes: "could not be read",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listCalls := 0
			bind := func(string, int) error {
				return tt.bindErr
			}
			list := func() ([]gnet.ConnectionStat, error) {
				listCalls++
				return tt.connections, tt.listErr
			}
			var notes strings.Builder

			err := checkPortWithListeners("127.0.0.1", 8080, bind, list, &notes)

			if tt.bindErr != nil {
				if !errors.Is(err, tt.bindErr) {
					t.Errorf("error = %v, want bind error %v", err, tt.bindErr)
				}
				if listCalls != 0 {
					t.Errorf("list called %d times after bind error, want 0", listCalls)
				}
				return
			}

			if listCalls != 1 {
				t.Errorf("list called %d times, want 1", listCalls)
			}
			if tt.wantErr == "" && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want it to contain %q", err, tt.wantErr)
			}
			if tt.wantNotes != "" && !strings.Contains(notes.String(), tt.wantNotes) {
				t.Errorf("notes = %q, want them to contain %q", notes.String(), tt.wantNotes)
			}
		})
	}
}

func TestCheckDefaultHTTPPortFreeSeesAWildcardListener(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS lets the two addresses coexist and the agent is not distributed there")
	}

	tests := []struct {
		name    string
		address string
	}{
		{name: "IPv4", address: "0.0.0.0:0"},
		{name: "IPv6", address: "[::]:0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", tt.address) // #nosec G102 - the test needs a wildcard listener
			if err != nil {
				if tt.address == "[::]:0" {
					t.Skipf("IPv6 listening failed: %v", err)
				}
				t.Fatalf("listen on %s: %v", tt.address, err)
			}

			port := listener.Addr().(*net.TCPAddr).Port
			checkErr := checkDefaultHTTPPortFree("127.0.0.1", port)
			if err := listener.Close(); err != nil {
				t.Fatalf("close listener: %v", err)
			}

			if checkErr == nil {
				t.Error("checkDefaultHTTPPortFree succeeded while a wildcard listener held the port")
			}
			if err := checkDefaultHTTPPortFree("127.0.0.1", port); err != nil {
				t.Errorf("checkDefaultHTTPPortFree failed after the listener closed: %v", err)
			}
		})
	}
}
