package diagsource

import (
	"errors"
	"testing"
)

func reset(t *testing.T) {
	t.Helper()
	mu.Lock()
	shared = sources{}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		shared = sources{}
		mu.Unlock()
	})
}

func TestNotInstalled(t *testing.T) {
	reset(t)
	if _, err := Doctor(); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Doctor: got %v, want ErrNotInstalled", err)
	}
	if _, err := Status(); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("Status: got %v, want ErrNotInstalled", err)
	}
}

func TestInstalled(t *testing.T) {
	reset(t)
	Install(
		func() ([]byte, error) { return []byte("doctor"), nil },
		func() ([]byte, error) { return []byte("status"), nil },
	)
	got, err := Doctor()
	if err != nil || string(got) != "doctor" {
		t.Fatalf("Doctor: got %q, %v", got, err)
	}
	got, err = Status()
	if err != nil || string(got) != "status" {
		t.Fatalf("Status: got %q, %v", got, err)
	}
}

func TestReinstallReplaces(t *testing.T) {
	reset(t)
	Install(
		func() ([]byte, error) { return []byte("first"), nil },
		func() ([]byte, error) { return nil, nil },
	)
	Install(
		func() ([]byte, error) { return []byte("second"), nil },
		func() ([]byte, error) { return nil, nil },
	)
	got, err := Doctor()
	if err != nil || string(got) != "second" {
		t.Fatalf("Doctor: got %q, %v, want second", got, err)
	}
}
