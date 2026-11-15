// Package mcp — JS JSON.stringify replication for tool outputs.
//
// successResult(data) renders `JSON.stringify(data, null, 2)`. The Go encoder
// differs from JS in two observable ways, both handled here:
//   - float64 NaN/±Inf → "null" (walk converts them to nil)
//   - encoding/json escapes <, >, & by default (SetEscapeHTML(false))
package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
)

// JSJSON — renders v exactly like `JSON.stringify(v, null, 2)`.
func JSJSON(v any) (string, error) {
	safe, err := jsSafe(v, false)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(safe); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// jsSafe converts v into JSON-agnostic containers (maps/slices/numbers),
// replicating encoding/json's field/tag behavior (including custom
// MarshalJSON types and embedded anonymous structs).
func jsSafe(v any, insideArray bool) (any, error) {
	if v == nil {
		return nil, nil
	}

	// Custom marshalers first (jsonOptString/jsonOptNullable).
	if m, ok := v.(json.Marshaler); ok {
		b, err := m.MarshalJSON()
		if err != nil {
			return nil, err
		}
		if len(b) == 0 {
			return nil, nil // nil optional (array would render null; object omits)
		}
		var parsed any
		if err := json.Unmarshal(b, &parsed); err != nil {
			return nil, err
		}
		return parsed, nil
	}

	switch x := v.(type) {
	case nil:
		return nil, nil
	case bool, string, int, int64:
		return x, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, nil
		}
		return x, nil
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface:
		if rv.IsNil() {
			return nil, nil
		}
		return jsSafe(rv.Elem().Interface(), insideArray)
	case reflect.Slice, reflect.Array:
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			item, err := jsSafe(rv.Index(i).Interface(), true)
			if err != nil {
				return nil, err
			}
			out[i] = item
		}
		return out, nil
	case reflect.Map:
		if rv.IsNil() {
			return nil, nil
		}
		out := map[string]any{}
		for _, k := range rv.MapKeys() {
			key := fmt.Sprintf("%v", k.Interface())
			val, err := jsSafe(rv.MapIndex(k).Interface(), insideArray)
			if err != nil {
				return nil, err
			}
			out[key] = val
		}
		return out, nil
	case reflect.Struct:
		return structToMap(rv)
	}
	return v, nil
}

// structToMap — encodes a struct like encoding/json: `json` tags, embedded
// anonymous structs flatten, unexported fields skip, omitempty observed.
func structToMap(rv reflect.Value) (map[string]any, error) {
	t := rv.Type()
	out := map[string]any{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue // unexported
		}
		tag := f.Tag.Get("json")
		parts := strings.Split(tag, ",")
		name := parts[0]
		omitempty := false
		for _, p := range parts[1:] {
			if p == "omitempty" {
				omitempty = true
			}
		}
		fieldVal := rv.Field(i)

		// Embedded anonymous struct without a name → promote (flatten).
		if name == "" && f.Anonymous && fieldVal.Kind() == reflect.Struct {
			embed, err := structToMap(fieldVal)
			if err != nil {
				return nil, err
			}
			for k, v := range embed {
				if _, exists := out[k]; !exists {
					out[k] = v
				}
			}
			continue
		}

		if name == "" {
			name = f.Name
		}
		if name == "-" {
			continue
		}

		val, err := jsSafe(fieldVal.Interface(), false)
		if err != nil {
			return nil, err
		}
		if omitempty && isEmptyJSON(fieldVal, val) {
			continue
		}
		out[name] = val
	}
	return out, nil
}

func isEmptyJSON(rv reflect.Value, converted any) bool {
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice:
		return rv.IsNil() || rv.Kind() == reflect.Slice && rv.Len() == 0 && converted == nil
	}
	switch cv := converted.(type) {
	case nil:
		return true
	case string:
		return cv == ""
	case bool:
		return !cv
	case float64:
		return cv == 0
	}
	return false
}
