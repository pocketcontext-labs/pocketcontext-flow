package flow

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// JSONSchema is a compact JSON Schema (draft-07 compatible) representation
// derived from Go structs for UI forms, validation, and v1->v2 compatibility checks.
type JSONSchema struct {
	Type                 string                `json:"type"`
	Properties           map[string]JSONSchema `json:"properties,omitempty"`
	Required             []string              `json:"required,omitempty"`
	Items                *JSONSchema           `json:"items,omitempty"`
	AdditionalProperties *bool                 `json:"additionalProperties,omitempty"`
	Description          string                `json:"description,omitempty"`
}

// SchemaFor reflects a Go type into a JSONSchema.
func SchemaFor(t reflect.Type) JSONSchema {
	return schemaForType(t, map[reflect.Type]bool{})
}

func schemaForType(t reflect.Type, seen map[reflect.Type]bool) JSONSchema {
	if t == nil {
		return JSONSchema{Type: "object"}
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == reflect.TypeOf(json.RawMessage{}) {
		return JSONSchema{Type: "object"}
	}
	if t.PkgPath() == "time" && t.Name() == "Time" {
		return JSONSchema{Type: "string", Description: "RFC3339 timestamp"}
	}
	switch t.Kind() {
	case reflect.String:
		return JSONSchema{Type: "string"}
	case reflect.Bool:
		return JSONSchema{Type: "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return JSONSchema{Type: "integer"}
	case reflect.Float32, reflect.Float64:
		return JSONSchema{Type: "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return JSONSchema{Type: "string", Description: "base64 bytes"}
		}
		elem := schemaForType(t.Elem(), seen)
		return JSONSchema{Type: "array", Items: &elem}
	case reflect.Map:
		return JSONSchema{Type: "object"}
	case reflect.Struct:
		if seen[t] {
			return JSONSchema{Type: "object"}
		}
		seen[t] = true
		defer delete(seen, t)
		props := make(map[string]JSONSchema)
		var req []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts := parseJSONTag(tag, f.Name)
			prop := schemaForType(f.Type, seen)
			if desc := f.Tag.Get("desc"); desc != "" {
				prop.Description = desc
			}
			props[name] = prop
			if !strings.Contains(opts, "omitempty") && f.Type.Kind() != reflect.Ptr {
				req = append(req, name)
			}
		}
		return JSONSchema{
			Type:       "object",
			Properties: props,
			Required:   req,
		}
	default:
		return JSONSchema{Type: "object"}
	}
}

func parseJSONTag(tag, fallback string) (string, string) {
	if tag == "" {
		return fallback, ""
	}
	parts := strings.SplitN(tag, ",", 2)
	name := parts[0]
	if name == "" {
		name = fallback
	}
	opts := ""
	if len(parts) > 1 {
		opts = parts[1]
	}
	return name, opts
}

// StrictDecode unmarshals JSON into a typed value and validates required fields
// so v1->v2 schema breaks are caught cleanly rather than silently zeroed.
func StrictDecode[T any](raw []byte) (T, error) {
	var zero T
	if len(strings.TrimSpace(string(raw))) == 0 {
		raw = []byte("{}")
	}
	var out T
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(&out); err != nil {
		return zero, fmt.Errorf("decode failed: %w", err)
	}
	// Check required struct fields on object inputs so v2 newly-added required
	// fields trigger a clear version mismatch when resuming a v1 run.
	rt := reflect.TypeOf(zero)
	for rt != nil && rt.Kind() == reflect.Ptr {
		rt = rt.Elem()
	}
	if rt != nil && rt.Kind() == reflect.Struct {
		var rawMap map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rawMap); err == nil {
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, opts := parseJSONTag(tag, f.Name)
				if !strings.Contains(opts, "omitempty") && f.Type.Kind() != reflect.Ptr {
					if _, present := rawMap[name]; !present {
						return zero, fmt.Errorf("missing required field %q", name)
					}
				}
			}
		}
	}
	return out, nil
}
