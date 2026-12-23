package main

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
)

// schemaID is the JSON Schema dialect metaSchema emits.
const schemaID = "https://json-schema.org/draft/2020-12/schema"

// schemaRules adds what validatePlan enforces to the reflected schema,
// keyed by "<Type>.<Field>". Everything else comes from the types.
var schemaRules = map[string]map[string]any{
	"plan.Status":      {"enum": []string{"open", "waiting", "working", "closed"}},
	"comment.Status":   {"enum": commentStatuses},
	"Issue.URL":        {"minLength": 1},
	"PR.URL":           {"minLength": 1},
	"item.Action":      {"minLength": 1},
	"deliverable.Text": {"minLength": 1},
}

// schemaItemRules is schemaRules for the elements of a slice field.
var schemaItemRules = map[string]map[string]any{
	"item.Jobs": {"pattern": jobNameRe.String()},
}

// metaSchema writes the JSON Schema of the plan JSON that `meta get`
// prints and `meta put` reads, reflected from the plan types.
func metaSchema(w io.Writer) error {
	s := jsonSchema(reflect.TypeOf(plan{}))
	s["$schema"] = schemaID
	s["title"] = "work plan"
	s["description"] = "A plan as `work meta get` prints it. `work meta put` " +
		"accepts the same shape; it also accepts omitted keys, which mean " +
		"their zero value, and keeps review comments a PR omits."
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("meta schema: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("meta schema: %w", err)
	}
	return nil
}

var timeType = reflect.TypeOf(time.Time{})

// jsonSchema returns the schema of values of type t as encoding/json
// marshals them: structs become closed objects whose properties follow
// the json tags (embedded structs flattened), and keys without
// omitempty or omitzero are required. A slice without omitempty can
// marshal as null.
func jsonSchema(t reflect.Type) map[string]any {
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t.Kind() == reflect.Pointer:
		s := jsonSchema(t.Elem())
		s["type"] = []any{s["type"], "null"}
		return s
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": jsonSchema(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": jsonSchema(t.Elem())}
	case reflect.Struct:
		props := map[string]any{}
		required := []string{}
		addStructFields(t, props, &required)
		return map[string]any{
			"type":                 "object",
			"properties":           props,
			"required":             required,
			"additionalProperties": false,
		}
	}
	return map[string]any{}
}

// addStructFields adds t's json-visible fields to props and required.
func addStructFields(t reflect.Type, props map[string]any, required *[]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous && f.Type.Kind() == reflect.Struct && f.Tag.Get("json") == "" {
			addStructFields(f.Type, props, required)
			continue
		}
		name, optional, ok := jsonName(f)
		if !ok {
			continue
		}
		s := jsonSchema(f.Type)
		if f.Type.Kind() == reflect.Slice && !optional {
			s["type"] = []any{"array", "null"}
		}
		key := t.Name() + "." + f.Name
		for k, v := range schemaRules[key] {
			s[k] = v
		}
		if items, ok := s["items"].(map[string]any); ok {
			for k, v := range schemaItemRules[key] {
				items[k] = v
			}
		}
		props[name] = s
		if !optional {
			*required = append(*required, name)
		}
	}
}

// jsonName returns the key encoding/json uses for f, whether the key may
// be omitted (omitempty or omitzero), and false when f is not encoded.
func jsonName(f reflect.StructField) (name string, optional, ok bool) {
	if !f.IsExported() {
		return "", false, false
	}
	tag := f.Tag.Get("json")
	if tag == "-" {
		return "", false, false
	}
	name, opts, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	for _, o := range strings.Split(opts, ",") {
		if o == "omitempty" || o == "omitzero" {
			optional = true
		}
	}
	return name, optional, true
}
