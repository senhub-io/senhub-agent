package spec

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestGroupLabelsReturnsCopy(t *testing.T) {
	first := GroupLabels()
	for key, want := range map[string]string{"connection": "Connection", "prtg": "PRTG"} {
		if got := first[key]; got != want {
			t.Errorf("GroupLabels()[%q] = %q, want %q", key, got, want)
		}
	}
	first["connection"] = "Changed"
	first["new"] = "New"
	second := GroupLabels()
	if got := second["connection"]; got != "Connection" {
		t.Fatalf("mutation changed a later call: connection = %q", got)
	}
	if _, ok := second["new"]; ok {
		t.Fatal("mutation added a key to a later call")
	}
}

func TestIsTargetParam(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{key: "host", want: true},
		{key: "url", want: true},
		{key: "base_url", want: true},
		{key: "dsn", want: true},
		{key: "port", want: true},
		{key: "connection_string", want: true},
		{key: "password", want: false},
		{key: "interval", want: false},
		{key: "timeout", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := IsTargetParam(tt.key); got != tt.want {
				t.Fatalf("IsTargetParam(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestCatalogParamsOrderAndDeepCopy(t *testing.T) {
	newInput := func() []ParamSpec {
		return []ParamSpec{
			{Key: "a", Kind: KindString},
			{Key: "last", Kind: KindString, Order: 5},
			{Key: "b", Kind: KindString},
			{Key: "first", Kind: KindString, Order: -1},
			{Key: "director", Kind: KindBlock, Fields: []ParamSpec{
				{Key: "z", Kind: KindString},
				{Key: "last", Kind: KindString, Order: 5},
				{Key: "a", Kind: KindString},
				{Key: "first", Kind: KindString, Order: -1},
			}},
		}
	}
	input := newInput()
	before := newInput()
	got := CatalogParams(input)

	wantOrder := []string{"first", "a", "b", "director", "last"}
	for i, want := range wantOrder {
		if got[i].Key != want {
			t.Fatalf("parameter %d = %q, want %q", i, got[i].Key, want)
		}
	}
	wantNested := []string{"first", "z", "a", "last"}
	for i, want := range wantNested {
		if got[3].Fields[i].Key != want {
			t.Fatalf("nested parameter %d = %q, want %q", i, got[3].Fields[i].Key, want)
		}
	}
	if !reflect.DeepEqual(input, before) {
		t.Fatalf("CatalogParams modified its input:\n got %#v\nwant %#v", input, before)
	}
	got[3].Fields[0].Key = "changed"
	if input[4].Fields[0].Key != "z" {
		t.Fatal("nested Fields slice aliases the input")
	}
}

func TestCatalogParamsDestination(t *testing.T) {
	input := []ParamSpec{
		{Key: "url", Kind: KindString},
		{Key: "port", Kind: KindInt},
		{Key: "dsn", Kind: KindString, Secret: true},
		{Key: "socket", Kind: KindString, Destination: true},
		{Key: "password", Kind: KindString},
		{Key: "director", Kind: KindBlock, Fields: []ParamSpec{
			{Key: "url", Kind: KindString},
		}},
	}
	got := CatalogParams(input)
	for _, i := range []int{0, 1, 3} {
		if !got[i].Destination {
			t.Errorf("%q was not marked Destination", got[i].Key)
		}
	}
	for _, i := range []int{2, 4, 5} {
		if got[i].Destination {
			t.Errorf("%q was unexpectedly marked Destination", got[i].Key)
		}
	}
	if !got[5].Fields[0].Destination {
		t.Error("nested director.url was not marked Destination")
	}
}

func TestProbeEntryV2(t *testing.T) {
	probe := Probe{
		DisplayName:     "Sample probe",
		Category:        "Databases",
		Summary:         "Checks a sample database",
		MultiInstance:   true,
		DefaultInterval: 60,
		Platforms:       []string{"linux", "windows"},
		Testable:        true,
	}
	got := ProbeEntryV2(probe, true)
	if !got.Licensed || got.DisplayName != probe.DisplayName || got.Category != probe.Category ||
		got.Summary != probe.Summary || got.MultiInstance != probe.MultiInstance ||
		got.DefaultInterval != probe.DefaultInterval || got.Testable != probe.Testable {
		t.Fatalf("ProbeEntryV2 did not copy the probe fields: %#v", got)
	}
	if !reflect.DeepEqual(got.Platforms, probe.Platforms) {
		t.Fatalf("Platforms = %v, want %v", got.Platforms, probe.Platforms)
	}
	if got.Params == nil || len(got.Params) != 0 {
		t.Fatalf("Params = %#v, want a non-nil empty slice", got.Params)
	}
}

func TestParamSpecCatalogJSONKeys(t *testing.T) {
	min, max := 1.5, 9.5
	param := ParamSpec{
		Key:         "value",
		Kind:        KindFloat,
		Min:         &min,
		Max:         &max,
		Label:       "Value",
		Order:       2,
		Destination: true,
		ShowWhen:    []Condition{{Key: "version", Values: []string{"v3"}}},
	}
	data, err := json.Marshal(param)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"min", "max", "show_when", "label", "order", "destination"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("JSON %s has no %q key", data, key)
		}
	}
}
