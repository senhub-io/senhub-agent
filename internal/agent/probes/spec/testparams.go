package spec

import (
	"encoding/json"
	"reflect"
)

// NamesHostFile reports whether the parameter value is a host file, directory,
// socket or program, by declaration or by its key or alternative spellings.
func (p ParamSpec) NamesHostFile() bool {
	if p.HostFile || p.Executable || IsFilePathParam(p.Key) {
		return true
	}
	for _, name := range p.AlsoAccepts {
		if IsFilePathParam(name) {
			return true
		}
	}
	return false
}

// TestParamsAllowed reports whether params follows the declared fields at every
// depth and sets no host file.
func (s Probe) TestParamsAllowed(params map[string]any) bool {
	return testWalk{}.fields(s.Params, params, nil)
}

// TestOverrideAllowed reports whether value may replace local, the value held
// by the local probe. Changed values must follow the declaration and name
// neither a host file nor a destination.
func (p ParamSpec) TestOverrideAllowed(value, local any) bool {
	return testWalk{adopting: true}.value(p, value, local)
}

type testWalk struct {
	adopting bool
}

func (w testWalk) fields(specs []ParamSpec, values, local map[string]any) bool {
	for key, value := range values {
		localValue, exists := local[key]
		if w.adopting && exists && sameJSON(value, localValue) {
			continue
		}
		p, ok := fieldFor(specs, key)
		if !ok {
			return false
		}
		if !w.value(p, value, localValue) {
			return false
		}
	}
	return true
}

func (w testWalk) value(p ParamSpec, value, local any) bool {
	if w.adopting && local != nil && sameJSON(value, local) {
		return true
	}
	if p.NamesHostFile() {
		if w.adopting {
			return false
		}
		if value == nil {
			return true
		}
		text, ok := value.(string)
		return ok && text == ""
	}
	if w.adopting && (p.Destination || IsTargetParam(p.Key)) {
		return false
	}
	if value == nil {
		return true
	}

	switch p.Kind {
	case KindString, KindInt, KindFloat, KindBool, KindDuration:
		return isScalar(value)
	case KindStringList:
		if isScalar(value) {
			return true
		}
		items, ok := asList(value)
		if !ok {
			return false
		}
		for _, item := range items {
			if !isScalar(item) {
				return false
			}
		}
		return true
	case KindMap:
		entries, ok := asKeyed(value)
		if !ok {
			return false
		}
		for key, entry := range entries {
			if !isScalar(entry) {
				return false
			}
			if IsFilePathParam(key) && entry != nil {
				text, ok := entry.(string)
				if !ok || text != "" {
					return false
				}
			}
		}
		return true
	case KindBlock:
		if entries, ok := asKeyed(value); ok {
			nestedLocal, _ := asKeyed(local)
			return w.fields(p.Fields, entries, nestedLocal)
		}
		if _, ok := value.(bool); ok {
			return true
		}
		if !isScalar(value) || p.ScalarMeans == "" {
			return false
		}
		field, ok := fieldFor(p.Fields, p.ScalarMeans)
		if !ok {
			return false
		}
		return w.value(field, value, nil)
	case KindBlockList:
		items, ok := asList(value)
		if !ok {
			return false
		}
		for _, item := range items {
			entries, ok := asKeyed(item)
			if !ok || !w.fields(p.Fields, entries, nil) {
				return false
			}
		}
		return true
	default:
		// A kind this walk does not know is refused.
		return false
	}
}

func fieldFor(specs []ParamSpec, key string) (ParamSpec, bool) {
	for _, p := range specs {
		if p.Key == key {
			return p, true
		}
	}
	for _, p := range specs {
		for _, name := range p.AlsoAccepts {
			if name == key {
				return p, true
			}
		}
	}
	return ParamSpec{}, false
}

func asKeyed(v any) (map[string]any, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Kind() != reflect.Map || rv.IsNil() {
		return nil, false
	}

	entries := make(map[string]any, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		key := iter.Key()
		for key.Kind() == reflect.Interface {
			if key.IsNil() {
				return nil, false
			}
			key = key.Elem()
		}
		if key.Kind() != reflect.String {
			return nil, false
		}
		name := key.String()
		if _, exists := entries[name]; exists {
			return nil, false
		}
		entries[name] = iter.Value().Interface()
	}
	return entries, true
}

func asList(v any) ([]any, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return nil, false
	}
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil, false
	}
	if rv.Type().Elem().Kind() == reflect.Uint8 {
		return nil, false
	}

	items := make([]any, rv.Len())
	for i := range items {
		items[i] = rv.Index(i).Interface()
	}
	return items, true
}

func isScalar(v any) bool {
	if v == nil {
		return true
	}
	switch reflect.TypeOf(v).Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

func sameJSON(a, b any) bool {
	aJSON, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bJSON, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(aJSON) == string(bJSON)
}
