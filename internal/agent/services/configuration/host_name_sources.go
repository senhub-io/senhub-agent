package configuration

import (
	"fmt"
	"strings"

	"senhub-agent.go/internal/agent/services/common"
)

// ResourceHostName returns the host.name an otlp strategy's resource
// block sets, or "" when none does. The first otlp entry that sets one
// wins: two entries naming the host differently are refused by
// HostNameConflict.
func ResourceHostName(storage []StorageConfig) string {
	for _, s := range storage {
		if v := otlpResourceHostName(s); v != "" {
			return v
		}
	}
	return ""
}

// HostNameOverride is the single name the agent uses for its own host
// when the operator sets one: global_tags host.name, else the otlp
// resource's host.name. Without the second source, a name set only in
// the resource reached the OTLP resource but not the entities, the
// metric tags or the other outputs.
func HostNameOverride(globalTags map[string]string, storage []StorageConfig) string {
	if v := strings.TrimSpace(globalTags[common.HostNameKey]); v != "" {
		return v
	}
	return ResourceHostName(storage)
}

// HostNameConflict reports an error when the configuration names the host
// twice with different values (global_tags and an otlp resource, or two
// otlp resources). One host has one name in every signal (telemetry
// contract, section 2); an ambiguous file is refused rather than guessed.
func HostNameConflict(globalTags map[string]string, storage []StorageConfig) error {
	type source struct{ where, value string }
	var seen []source
	if v := strings.TrimSpace(globalTags[common.HostNameKey]); v != "" {
		seen = append(seen, source{"global_tags", v})
	}
	for _, s := range storage {
		if v := otlpResourceHostName(s); v != "" {
			seen = append(seen, source{fmt.Sprintf("storage %q resource", s.Name), v})
		}
	}
	for _, o := range seen[min(1, len(seen)):] {
		if !strings.EqualFold(strings.TrimSuffix(o.value, "."), strings.TrimSuffix(seen[0].value, ".")) {
			return fmt.Errorf("host.name is set twice with different values: %s says %q, %s says %q; keep one",
				seen[0].where, seen[0].value, o.where, o.value)
		}
	}
	return nil
}

func otlpResourceHostName(s StorageConfig) string {
	if s.Name != "otlp" {
		return ""
	}
	var v interface{}
	switch r := s.Params["resource"].(type) {
	case map[string]interface{}:
		v = r[common.HostNameKey]
	case map[interface{}]interface{}:
		v = r[common.HostNameKey]
	}
	str, _ := v.(string)
	return strings.TrimSpace(str)
}
