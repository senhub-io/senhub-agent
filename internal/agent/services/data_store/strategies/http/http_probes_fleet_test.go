package http

import (
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestWithFleetProbes(t *testing.T) {
	restore := extension.SetManagedFieldsSource(func() map[string]extension.ManagedFields {
		return map[string]extension.ManagedFields{
			"pg":        {Type: "pglock", Set: []string{"params.port"}, Open: nil},
			"fleet-web": {Added: true, Type: "http_check", Set: []string{"params.url"}},
		}
	})
	t.Cleanup(restore)

	list := []configuredProbe{
		{Name: "pg", Type: "pglock"},
		{Name: "local", Type: "cpu"},
	}
	got := withFleetProbes(list)

	if len(got) != 3 {
		t.Fatalf("got %d probes, want 3", len(got))
	}
	if got[0].Name != "pg" {
		t.Fatalf("got[0].Name = %q, want %q", got[0].Name, "pg")
	}
	if got[0].Fleet == nil {
		t.Fatal("pg has no fleet fields, want set")
	}
	if !reflect.DeepEqual(got[0].Fleet.Set, []string{"params.port"}) {
		t.Fatalf("pg fleet Set = %v, want [params.port]", got[0].Fleet.Set)
	}
	if got[1].Name != "local" {
		t.Fatalf("got[1].Name = %q, want %q", got[1].Name, "local")
	}
	if got[1].Fleet != nil {
		t.Fatal("local has fleet fields, want nil")
	}
	if got[2].Name != "fleet-web" {
		t.Fatalf("got[2].Name = %q, want %q", got[2].Name, "fleet-web")
	}
	if got[2].Type != "http_check" {
		t.Fatalf("fleet-web Type = %q, want %q", got[2].Type, "http_check")
	}
	if got[2].Fleet == nil || !got[2].Fleet.Added {
		t.Fatal("fleet-web Fleet.Added is false, want true")
	}

	// Without a source, the list is returned unchanged.
	restore()
	list = []configuredProbe{{Name: "local", Type: "cpu"}}
	got = withFleetProbes(list)
	if len(got) != 1 || got[0].Name != "local" || got[0].Fleet != nil {
		t.Fatalf("without source, got %+v, want the original list unchanged", got)
	}
}
