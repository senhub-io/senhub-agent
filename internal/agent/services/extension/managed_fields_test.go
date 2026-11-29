package extension

import "testing"

func TestManagedFields(t *testing.T) {
	if _, ok := ManagedFieldsFor("pg-a"); ok {
		t.Fatalf("expected ok == false without a source")
	}
	if all := AllManagedFields(); all != nil {
		t.Fatalf("expected nil without a source, got %v", all)
	}

	restore := SetManagedFieldsSource(func() map[string]ManagedFields {
		return map[string]ManagedFields{
			"PG-A": {
				Set:  []string{"params.connect_timeout", "enabled"},
				Open: []string{"params.connect_timeout"},
			},
		}
	})
	defer restore()

	mf, ok := ManagedFieldsFor("pg-a")
	if !ok {
		t.Fatalf("expected probe pg-a to be found")
	}
	if !mf.Locked("enabled") {
		t.Errorf("expected enabled to be locked")
	}
	if mf.Locked("params.connect_timeout") {
		t.Errorf("expected params.connect_timeout to be open")
	}
	if mf.Locked("params.port") {
		t.Errorf("expected params.port not to be locked (not set)")
	}
	if got := len(AllManagedFields()); got != 1 {
		t.Errorf("expected 1 managed probe, got %d", got)
	}

	restore()
	if _, ok := ManagedFieldsFor("pg-a"); ok {
		t.Fatalf("expected source to be restored to none")
	}
}
