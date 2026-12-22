package spec

import (
	"regexp"
	"sort"
)

// SchemaVersion is the version of the parameter description published in
// catalogue v2 (io.senhub.catalog/v2) and by the console's catalogue
// endpoints. It changes only when a consumer would misread the new shape.
const SchemaVersion = 1

var groupLabels = map[string]string{
	"connection":  "Connection",
	"auth":        "Authentication",
	"tls":         "TLS",
	"collection":  "Collection",
	"replication": "Replication",
	"detail":      "Detail metrics",
	"identity":    "Identity",
	"metrics":     "Metrics",
	"discovery":   "Topology discovery",
	"targets":     "Targets",
	"request":     "Request",
	"source":      "Source",
	"filter":      "Filters",
	"advanced":    "Advanced",
	"command":     "Command",
	"privacy":     "Privacy",
	"parsing":     "Parsing",
	"filtering":   "Filtering",
	"selection":   "Selection",
	"listen":      "Listen",
	"cache":       "Cache",
	"prometheus":  "Prometheus",
	"signals":     "Signals",
	"delivery":    "Delivery",
	"resource":    "Resource attributes",
	"memory":      "Memory and persistence",
	"governance":  "Governance",
	"general":     "General",
	"settings":    "Settings",
	"prtg":        "PRTG",
	"passive":     "Passive checks",
	"console":     "Console",
}

// GroupLabels returns a fresh copy of the catalogue's group labels.
func GroupLabels() map[string]string {
	out := make(map[string]string, len(groupLabels))
	for key, label := range groupLabels {
		out[key] = label
	}
	return out
}

var targetParamPattern = regexp.MustCompile(`(?i)(^|_)(host|hosts|hostname|url|urls|uri|endpoint|endpoints|address|addresses|addr|server|servers|dsn|target|targets|domain|ip|port|connection|connection_string|broker|brokers)$`)

// IsTargetParam reports whether a parameter key says where a probe
// connects. An overlay that adopts a local probe may not change such a
// parameter while the probe keeps a local secret, and catalogue v2 marks
// it Destination: one rule for both.
func IsTargetParam(key string) bool {
	return targetParamPattern.MatchString(key)
}

// CatalogParams returns a deep copy sorted by Order at every depth, equal
// orders keeping declaration order, with Destination set on the keys
// IsTargetParam recognises, secrets excepted.
func CatalogParams(params []ParamSpec) []ParamSpec {
	if len(params) == 0 {
		return nil
	}
	out := make([]ParamSpec, len(params))
	for i, p := range params {
		p.ReadableKeys = cloneStrings(p.ReadableKeys)
		p.Enum = cloneStrings(p.Enum)
		p.AlsoAccepts = cloneStrings(p.AlsoAccepts)
		p.EssentialWhen = cloneConditions(p.EssentialWhen)
		p.ShowWhen = cloneConditions(p.ShowWhen)
		p.Fields = CatalogParams(p.Fields)
		p.Destination = p.Destination || (!p.Secret && IsTargetParam(p.Key))
		out[i] = p
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneConditions(in []Condition) []Condition {
	if in == nil {
		return nil
	}
	out := make([]Condition, len(in))
	for i, condition := range in {
		out[i] = condition
		out[i].Values = cloneStrings(condition.Values)
	}
	return out
}

// CatalogProbeV2 is one probe type in catalogue v2.
type CatalogProbeV2 struct {
	Licensed        bool        `json:"licensed"`
	DisplayName     string      `json:"display_name"`
	Category        string      `json:"category,omitempty"`
	Summary         string      `json:"summary,omitempty"`
	MultiInstance   bool        `json:"multi_instance"`
	DefaultInterval int         `json:"default_interval,omitempty"`
	Platforms       []string    `json:"platforms,omitempty"`
	Testable        bool        `json:"testable"`
	Params          []ParamSpec `json:"params"`
}

// CatalogOutputV2 is one output type in catalogue v2.
type CatalogOutputV2 struct {
	DisplayName string      `json:"display_name"`
	Summary     string      `json:"summary,omitempty"`
	Mode        string      `json:"mode"`
	Singleton   bool        `json:"singleton,omitempty"`
	Params      []ParamSpec `json:"params"`
}

// ProbeEntryV2 describes a probe type for catalogue v2; licensed is the caller's licence verdict.
func ProbeEntryV2(p Probe, licensed bool) CatalogProbeV2 {
	params := CatalogParams(p.Params)
	if params == nil {
		params = []ParamSpec{}
	}
	return CatalogProbeV2{
		Licensed:        licensed,
		DisplayName:     p.DisplayName,
		Category:        p.Category,
		Summary:         p.Summary,
		MultiInstance:   p.MultiInstance,
		DefaultInterval: p.DefaultInterval,
		Platforms:       cloneStrings(p.Platforms),
		Testable:        p.Testable,
		Params:          params,
	}
}
