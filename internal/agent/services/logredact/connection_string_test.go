package logredact

import (
	"strings"
	"testing"
)

func TestConnectionStringIsSecretKey(t *testing.T) {
	if !IsSecretKey("connection_string") {
		t.Error("connection_string should be recognised as a secret key")
	}
}

func TestConnectionStringValueMasked(t *testing.T) {
	const value = "Server=db01;Database=app;User=svc;Password=abc123"
	in := "connection_string=" + value
	out := String(in)
	if strings.Contains(out, value) {
		t.Errorf("connection_string value was not masked: %q", out)
	}
	if !strings.Contains(out, "connection_string=") {
		t.Errorf("the key should remain: %q", out)
	}
}
