package otlp

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
)

// TestLocalEndpointFormsAreDialled verifies that local endpoint forms are dialled.
func TestLocalEndpointFormsAreDialled(t *testing.T) {
	check := func(t *testing.T, protocol, endpoint string, c *fakeCollector) {
		t.Helper()
		if err := exportTo(t, protocol, endpoint); err != nil {
			t.Fatalf("exportTo(%q) failed: %v", endpoint, err)
		}
		if got := c.attemptCount(); got != 1 {
			t.Fatalf("collector received %d requests, want 1", got)
		}
	}
	tcpPort := func(t *testing.T, listener net.Listener) string {
		t.Helper()
		_, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatalf("SplitHostPort(%q): %v", listener.Addr(), err)
		}
		return port
	}

	t.Run("unix absolute", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix sockets are unavailable on windows")
		}
		dir, err := os.MkdirTemp("", "ep")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		socket := filepath.Join(dir, "otel@1.sock")
		c, listener := serveOn(t, "grpc", "unix", socket)
		if listener == nil {
			t.Fatalf("could not listen on %q", socket)
		}
		check(t, "grpc", "unix:"+socket, c)
	})

	for _, tt := range []struct {
		name     string
		protocol string
		endpoint func(string) string
	}{
		{
			name:     "empty host grpc",
			protocol: "grpc",
			endpoint: func(port string) string { return ":" + port },
		},
		{
			name:     "empty host http",
			protocol: "http",
			endpoint: func(port string) string { return ":" + port },
		},
		{
			name:     "dns target",
			protocol: "grpc",
			endpoint: func(port string) string { return "dns:127.0.0.1:" + port },
		},
		{
			name:     "passthrough target",
			protocol: "grpc",
			endpoint: func(port string) string { return "passthrough:127.0.0.1:" + port },
		},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			c, listener := serveOn(t, tt.protocol, "tcp", "127.0.0.1:0")
			if listener == nil {
				t.Fatal("could not listen on 127.0.0.1:0")
			}
			check(t, tt.protocol, tt.endpoint(tcpPort(t, listener)), c)
		})
	}

	t.Run("named port", func(t *testing.T) {
		var collector *fakeCollector
		var endpoint string
		ctx := context.Background()
		for _, name := range []string{"http-alt", "otlp", "mysql", "postgresql", "amqp", "xmpp-client"} {
			port, err := net.DefaultResolver.LookupPort(ctx, "tcp", name)
			if err != nil || port < 1024 {
				continue
			}
			candidate, listener := serveOn(t, "grpc", "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if listener == nil {
				continue
			}
			collector = candidate
			endpoint = "127.0.0.1:" + name
			break
		}
		if collector == nil {
			t.Skip("no usable named port")
		}
		check(t, "grpc", endpoint, collector)
	})

	t.Run("link-local zone", func(t *testing.T) {
		interfaces, err := net.Interfaces()
		if err != nil {
			t.Skipf("Interfaces: %v", err)
		}
		var ipText, zone string
		found := false
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp == 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				var ip net.IP
				switch a := addr.(type) {
				case *net.IPNet:
					ip = a.IP
				case *net.IPAddr:
					ip = a.IP
				default:
					continue
				}
				if ip.To4() != nil || !ip.IsLinkLocalUnicast() {
					continue
				}
				address := "[" + ip.String() + "%" + iface.Name + "]:0"
				_, listener := serveOn(t, "grpc", "tcp", address)
				if listener == nil {
					continue
				}
				ipText = ip.String()
				zone = iface.Name
				found = true
				break
			}
			if found {
				break
			}
		}
		if !found {
			t.Skip("no usable IPv6 link-local interface")
		}

		for _, tt := range []struct {
			name     string
			protocol string
			endpoint func(string) string
		}{
			{
				name:     "grpc zone",
				protocol: "grpc",
				endpoint: func(port string) string {
					return "[" + ipText + "%" + zone + "]:" + port
				},
			},
			{
				name:     "grpc escaped zone",
				protocol: "grpc",
				endpoint: func(port string) string {
					return "[" + ipText + "%25" + zone + "]:" + port
				},
			},
			{
				name:     "http zone",
				protocol: "http",
				endpoint: func(port string) string {
					return "[" + ipText + "%" + zone + "]:" + port
				},
			},
			{
				name:     "http URL escaped zone",
				protocol: "http",
				endpoint: func(port string) string {
					return "http://[" + ipText + "%25" + url.PathEscape(zone) + "]:" + port
				},
			},
		} {
			tt := tt
			t.Run(tt.name, func(t *testing.T) {
				address := "[" + ipText + "%" + zone + "]:0"
				c, listener := serveOn(t, tt.protocol, "tcp", address)
				if listener == nil {
					t.Fatalf("could not listen on %q", address)
				}
				check(t, tt.protocol, tt.endpoint(tcpPort(t, listener)), c)
			})
		}
	})
}

// TestMisleadingEndpointsAreRefused verifies that misleading endpoints are rejected without exposing them in errors.
func TestMisleadingEndpointsAreRefused(t *testing.T) {
	for _, tt := range []struct {
		name     string
		endpoint string
	}{
		{name: "userinfo with host", endpoint: "ok.example:1@127.0.0.1:4317"},
		{name: "userinfo with password", endpoint: "user:pw@127.0.0.1:4317"},
		{name: "fragment with host", endpoint: "127.0.0.1:4317#@ok.example"},
		{name: "escaped port separator", endpoint: "127.0.0.1%3A4317"},
		{name: "escaped host", endpoint: "%31%32%37.0.0.1:4317"},
		{name: "escape after the zone", endpoint: "[::1%25x]%3A1:4317"},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			base := func() configuration.StorageConfigParams {
				return configuration.StorageConfigParams{
					"protocol": "grpc",
					"tls":      map[string]interface{}{"enabled": false},
					"retry":    map[string]interface{}{"enabled": false},
				}
			}
			variants := []struct {
				name string
				set  func(configuration.StorageConfigParams)
			}{
				{
					name: "endpoint",
					set: func(params configuration.StorageConfigParams) {
						params["endpoint"] = tt.endpoint
					},
				},
				{
					name: "fallback_endpoints",
					set: func(params configuration.StorageConfigParams) {
						params["endpoint"] = "collector.example:4317"
						params["fallback_endpoints"] = []interface{}{tt.endpoint}
					},
				},
				{
					name: "signals",
					set: func(params configuration.StorageConfigParams) {
						params["endpoint"] = "collector.example:4317"
						params["signals"] = map[string]interface{}{
							"metrics": map[string]interface{}{"endpoint": tt.endpoint},
						}
					},
				},
			}
			for _, variant := range variants {
				variant := variant
				t.Run(variant.name, func(t *testing.T) {
					params := base()
					variant.set(params)
					_, err := ParseConfig(params)
					if err == nil {
						t.Error("ParseConfig succeeded, want an error")
						return
					}
					if strings.Contains(err.Error(), tt.endpoint) {
						t.Errorf("error contains endpoint %q: %v", tt.endpoint, err)
					}
				})
			}
		})
	}
}

// TestGRPCEndpointEscapesTheZone verifies that percent signs in IPv6 zones are escaped exactly once.
func TestGRPCEndpointEscapesTheZone(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
	}{
		{in: "[fe80::1%eth0]:4317", want: "[fe80::1%25eth0]:4317"},
		{in: "[fe80::1%25eth0]:4317", want: "[fe80::1%25eth0]:4317"},
		{in: "[fe80::1%31]:4317", want: "[fe80::1%2531]:4317"},
		{in: "[fe80::1%25]:4317", want: "[fe80::1%2525]:4317"},
		{in: "[::1%3A4317]:4317", want: "[::1%253A4317]:4317"},
		{in: "[::1]:4317", want: "[::1]:4317"},
		{in: "collector.example:4317", want: "collector.example:4317"},
		{in: "unix:/run/a%b.sock", want: "unix:/run/a%b.sock"},
		{in: "", want: ""},
	} {
		tt := tt
		t.Run(tt.in, func(t *testing.T) {
			if got := grpcEndpoint(tt.in); got != tt.want {
				t.Errorf("grpcEndpoint(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
