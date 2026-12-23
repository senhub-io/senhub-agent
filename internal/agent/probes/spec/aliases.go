package spec

import (
	"math"
	"reflect"
	"strconv"
)

// WithoutOtherNames leaves out other names before managed values are written.
// Otherwise, a parser reading two names of one parameter could let the local value win over, or add to, the managed one.
// A managed null gives no value, so it removes no other name and turns nothing on or off.
func WithoutOtherNames(params []ParamSpec, local, managed map[string]any) map[string]any {
	result := make(map[string]any, len(local))
	for key, value := range local {
		result[key] = value
	}

	var turnOn, turnOff []ParamSpec
	for key, managedValue := range managed {
		if managedValue == nil {
			continue
		}
		p, ok := ParamNamed(params, key)
		if !ok {
			continue
		}
		for _, name := range paramNames(p) {
			if name == key {
				continue
			}
			if _, kept := managed[name]; kept {
				continue
			}
			localValue, present := local[name]
			if !present {
				continue
			}
			delete(result, name)
			sibling, aliased := aliasTarget(params, p, name, localValue)
			if aliased && !given(local, sibling) && !given(managed, sibling) {
				turnOn = append(turnOn, sibling)
			}
		}
		sibling, aliased := aliasTarget(params, p, key, managedValue)
		if aliased && !given(managed, sibling) {
			turnOff = append(turnOff, sibling)
		}
	}
	for _, sibling := range turnOn {
		result[sibling.Key] = true
	}
	for _, sibling := range turnOff {
		for _, name := range paramNames(sibling) {
			delete(result, name)
		}
	}
	return result
}

func paramNames(p ParamSpec) []string {
	return append([]string{p.Key}, p.AlsoAccepts...)
}

func given(values map[string]any, p ParamSpec) bool {
	for _, name := range paramNames(p) {
		if _, ok := values[name]; ok {
			return true
		}
	}
	return false
}

func aliasTarget(params []ParamSpec, p ParamSpec, name string, value any) (ParamSpec, bool) {
	key, ok := p.AliasTurnsOn[name]
	if !ok || !wholePositive(value) {
		return ParamSpec{}, false
	}
	return ParamNamed(params, key)
}

func wholePositive(value any) bool {
	v := reflect.ValueOf(value)
	if !v.IsValid() {
		return false
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() > 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() > 0
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		return f > 0 && !math.IsInf(f, 0) && f == math.Trunc(f)
	case reflect.String:
		n, err := strconv.Atoi(v.String())
		return err == nil && n > 0
	}
	return false
}
