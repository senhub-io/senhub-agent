//go:build linux

package auto_update

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestRootConfiguredRegistry(t *testing.T) {
	tests := []struct {
		name    string
		content rootRegistryContent
		readErr error
		want    string
	}{
		{
			name: "valid",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://eu-west-1.intake.senhub.io"),
				exists:        true,
			},
			want: "https://eu-west-1.intake.senhub.io",
		},
		{
			name: "trailing-newline",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o644),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://reg.example\n"),
				exists:        true,
			},
			want: "https://reg.example",
		},
		{
			name:    "absent",
			content: rootRegistryContent{exists: false},
			want:    "",
		},
		{
			name:    "read-error",
			content: rootRegistryContent{},
			readErr: errors.New("boom"),
			want:    "",
		},
		{
			name: "untrusted-parent",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: false,
				data:          []byte("https://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "not-regular",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       false,
				parentTrusted: true,
				data:          []byte("https://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "not-root",
			content: rootRegistryContent{
				uid:           1000,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "group-writable",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o664),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "world-writable",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o666),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "too-large",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte(strings.Repeat("a", 4097)),
				exists:        true,
			},
			want: "",
		},
		{
			name: "not-https",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("http://reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "no-host",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "userinfo",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("https://evil@reg.example"),
				exists:        true,
			},
			want: "",
		},
		{
			name: "not-url",
			content: rootRegistryContent{
				uid:           0,
				mode:          os.FileMode(0o600),
				regular:       true,
				parentTrusted: true,
				data:          []byte("://%zz"),
				exists:        true,
			},
			want: "",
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
			got := rootConfiguredRegistry(nil)
			if got != tc.want {
				t.Fatalf("rootConfiguredRegistry() = %q, want %q", got, tc.want)
			}
		})
	}
}
