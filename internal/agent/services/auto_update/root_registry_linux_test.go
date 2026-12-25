//go:build linux

package auto_update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRootConfiguredRegistry(t *testing.T) {
	tests := []struct {
		name       string
		content    rootRegistryContent
		readErr    error
		wantURL    string
		wantRefuse bool
	}{
		{
			name: "valid",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("https://eu-west-1.intake.senhub.io"),
			},
			wantURL:    "https://eu-west-1.intake.senhub.io",
			wantRefuse: false,
		},
		{
			name: "trailing-newline",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o644,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("https://reg.example\n"),
			},
			wantURL:    "https://reg.example",
			wantRefuse: false,
		},
		{
			name: "absent",
			content: rootRegistryContent{
				exists: false,
			},
			wantURL:    "",
			wantRefuse: false,
		},
		{
			name:       "read-error",
			content:    rootRegistryContent{},
			readErr:    errors.New("boom"),
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "untrusted-parent",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: false,
				exists:        true,
				data:          []byte("https://reg.example"),
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "not-regular",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       false,
				parentTrusted: true,
				exists:        true,
				data:          nil,
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "not-root",
			content: rootRegistryContent{
				uid:           1000,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          nil,
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "group-writable",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o664,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          nil,
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "world-writable",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o666,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          nil,
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "too-large",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte(strings.Repeat("a", 4097)),
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "not-https",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("http://reg.example"),
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "no-host",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("https://"),
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "userinfo",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("https://evil@reg.example"),
			},
			wantURL:    "",
			wantRefuse: true,
		},
		{
			name: "not-url",
			content: rootRegistryContent{
				uid:           0,
				mode:          0o600,
				regular:       true,
				parentTrusted: true,
				exists:        true,
				data:          []byte("://%zz"),
			},
			wantURL:    "",
			wantRefuse: true,
		},
	}

	orig := readRootRegistryVerified
	defer func() {
		readRootRegistryVerified = orig
	}()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			readRootRegistryVerified = func(string) (rootRegistryContent, error) {
				return tc.content, tc.readErr
			}

			got, refuse := rootConfiguredRegistry(nil)
			if got != tc.wantURL || refuse != tc.wantRefuse {
				t.Fatalf("rootConfiguredRegistry() = (%q, %v), want (%q, %v)", got, refuse, tc.wantURL, tc.wantRefuse)
			}
		})
	}
}

func TestReadRootRegistryVerifiedFifoDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "registry.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo not supported: %v", err)
	}

	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		defer w.Close()
		_, _ = w.Write([]byte("x"))
	}()

	type result struct {
		c   rootRegistryContent
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := readRootRegistryVerified(fifo)
		ch <- result{c: c, err: err}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			t.Fatalf("readRootRegistryVerified(fifo) unexpected error: %v", res.err)
		}
		if res.c.regular {
			t.Fatalf("expected c.regular to be false for FIFO")
		}
		if res.c.data != nil {
			t.Fatalf("expected c.data to be nil for FIFO, got %q", res.c.data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readRootRegistryVerified(fifo) blocked on FIFO")
	}
}
