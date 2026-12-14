package configuration

import "testing"

func otlpWithResourceName(name string) StorageConfig {
	return StorageConfig{Name: "otlp", Params: StorageConfigParams{
		"resource": map[string]interface{}{"host.name": name},
	}}
}

func TestHostNameOverride_ReadsGlobalTagsThenResource(t *testing.T) {
	storage := []StorageConfig{{Name: "http"}, otlpWithResourceName("web-01.example.net")}
	if got := HostNameOverride(nil, storage); got != "web-01.example.net" {
		t.Errorf("resource only: got %q", got)
	}
	tags := map[string]string{"host.name": "web-01.example.net"}
	if got := HostNameOverride(tags, nil); got != "web-01.example.net" {
		t.Errorf("global_tags only: got %q", got)
	}
	if got := HostNameOverride(nil, []StorageConfig{{Name: "otlp"}}); got != "" {
		t.Errorf("no source: got %q", got)
	}
}

func TestHostNameConflict_RefusesTwoDifferentNames(t *testing.T) {
	cases := []struct {
		name    string
		tags    map[string]string
		storage []StorageConfig
		wantErr bool
	}{
		{"none", nil, nil, false},
		{"global only", map[string]string{"host.name": "a.example"}, nil, false},
		{"same in both", map[string]string{"host.name": "a.example"}, []StorageConfig{otlpWithResourceName("A.example")}, false},
		{"trailing dot only", map[string]string{"host.name": "a.example."}, []StorageConfig{otlpWithResourceName("a.example")}, false},
		{"different", map[string]string{"host.name": "a.example"}, []StorageConfig{otlpWithResourceName("b.example")}, true},
		{"two resources differ", nil, []StorageConfig{otlpWithResourceName("a"), otlpWithResourceName("b")}, true},
	}
	for _, c := range cases {
		if err := HostNameConflict(c.tags, c.storage); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
}
