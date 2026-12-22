package app

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckHTTPPortFree(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	err = checkHTTPPortFree("127.0.0.1", port)
	if err == nil {
		t.Fatalf("port %d is held by the test listener, the check must refuse it", port)
	}
	if !strings.Contains(err.Error(), "--http-port") {
		t.Errorf("the refusal must name the way out, got: %v", err)
	}

	ln.Close()
	if err := checkHTTPPortFree("127.0.0.1", port); err != nil {
		t.Errorf("port %d was released, the check must accept it: %v", port, err)
	}
}

func TestTakenPortWarning(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	portErr := checkHTTPPortFree("127.0.0.1", port)
	if portErr == nil {
		t.Fatal("checkHTTPPortFree succeeded while the port was held")
	}

	configPath := filepath.Join(t.TempDir(), "agent.yaml")
	got := takenPortWarning(portErr, "127.0.0.1", port, configPath)
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("net.SplitHostPort: %v", err)
	}
	fragmentPath := filepath.Join(filepath.Dir(configPath), "strategies.d", "00-http.yaml")

	for _, want := range []string{"will not start", portText, fragmentPath} {
		if !strings.Contains(got, want) {
			t.Errorf("takenPortWarning() = %q, want it to contain %q", got, want)
		}
	}
	for _, unwanted := range []string{"--http-port", "will not answer"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("takenPortWarning() = %q, must not contain %q", got, unwanted)
		}
	}
}
