package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestMetaSchemaValidatesGet(t *testing.T) {
	tempWorkDir(t)
	dir, err := stubDir(splitFixture("").Issues[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	p := splitFixture(dir)
	p.Due = time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	p.Slug = "probe"
	p.Issues[0].Deliverable = []deliverable{{Text: "runbook", Done: true}}
	p.Issues[0].Change = []item{{Action: "retry", Confirmation: "it retries", Jobs: []string{"test-1"}}}
	p.Issues[0].Project = IssueProject{URL: "https://github.com/orgs/o/projects/1", Status: "Todo"}
	p.PRs[0].Deploy = []item{{Action: "roll", Done: true}}
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := metaGet(dir, &got); err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(got.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	schema := schemaTree(t)
	if errs := validateSchema(schema, doc, "$"); len(errs) > 0 {
		t.Errorf("meta get output does not validate:\n%v\n%s", errs, got.String())
	}
	if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
		t.Errorf("$schema = %v", schema["$schema"])
	}

	// The checker is not vacuous.
	bad := map[string]any{}
	_ = json.Unmarshal(got.Bytes(), &bad)
	bad["status"] = "busy"
	bad["bogus"] = 1
	bad["issue"].([]any)[0].(map[string]any)["change"].([]any)[0].(map[string]any)["jobs"] = []any{"../x"}
	if errs := validateSchema(schema, bad, "$"); len(errs) < 3 {
		t.Errorf("bad plan errors = %v, want status, bogus, and job name", errs)
	}
}

func TestMetaSchemaEnumsAndPatterns(t *testing.T) {
	s := schemaTree(t)
	props := s["properties"].(map[string]any)
	if got := props["status"].(map[string]any)["enum"]; !reflect.DeepEqual(got, []any{"open", "waiting", "working", "closed"}) {
		t.Errorf("status enum = %v", got)
	}
	item := props["pr"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	jobs := item["deploy"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["jobs"].(map[string]any)
	if got := jobs["items"].(map[string]any)["pattern"]; got != jobNameRe.String() {
		t.Errorf("job pattern = %v", got)
	}
	cstatus := item["comment"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["status"].(map[string]any)
	if got := cstatus["enum"]; !reflect.DeepEqual(got, []any{"", "open", "pending", "done", "closed"}) {
		t.Errorf("comment status enum = %v", got)
	}
}

func TestSchemaFollowsTypes(t *testing.T) {
	// Every json field of the plan types is in the schema.
	s := schemaTree(t)
	checkFields(t, reflect.TypeOf(plan{}), s)

	// A field added to a type appears with no other change.
	type grown struct {
		plan
		Extra []int `json:"extra,omitempty"`
	}
	data, err := json.Marshal(jsonSchema(reflect.TypeOf(grown{})))
	if err != nil {
		t.Fatal(err)
	}
	var g map[string]any
	_ = json.Unmarshal(data, &g)
	extra, ok := g["properties"].(map[string]any)["extra"].(map[string]any)
	if !ok || extra["type"] != "array" || extra["items"].(map[string]any)["type"] != "integer" {
		t.Errorf("extra = %v", g["properties"].(map[string]any)["extra"])
	}
	if _, ok := g["properties"].(map[string]any)["title"]; !ok {
		t.Errorf("embedded plan fields not flattened")
	}
}

// checkFields asserts every exported, json-visible field of struct type
// typ is a property of schema s, recursing into nested structs.
func checkFields(t *testing.T, typ reflect.Type, s map[string]any) {
	t.Helper()
	props, _ := s["properties"].(map[string]any)
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, _, _ := jsonName(f)
		if name == "" {
			continue
		}
		sub, ok := props[name].(map[string]any)
		if !ok {
			t.Errorf("%s.%s (%s) missing from schema", typ.Name(), f.Name, name)
			continue
		}
		ft := f.Type
		if ft.Kind() == reflect.Slice {
			ft = ft.Elem()
			sub, _ = sub["items"].(map[string]any)
		}
		if ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Time{}) {
			checkFields(t, ft, sub)
		}
	}
}

func schemaTree(t *testing.T) map[string]any {
	t.Helper()
	var out bytes.Buffer
	if err := metaSchema(&out); err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(out.Bytes(), &s); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	return s
}

// validateSchema is a small structural checker for the keywords the plan
// schema uses: type, required, properties, additionalProperties, items,
// enum, pattern, minLength, format.
func validateSchema(s map[string]any, v any, at string) []string {
	var errs []string
	if types, ok := s["type"]; ok && !typeMatches(types, v) {
		return []string{fmt.Sprintf("%s: %T does not match type %v", at, v, types)}
	}
	if enum, ok := s["enum"].([]any); ok && !slices.ContainsFunc(enum, func(e any) bool { return e == v }) {
		errs = append(errs, fmt.Sprintf("%s: %v not in %v", at, v, enum))
	}
	if str, ok := v.(string); ok {
		if pat, ok := s["pattern"].(string); ok && !regexp.MustCompile(pat).MatchString(str) {
			errs = append(errs, fmt.Sprintf("%s: %q does not match %s", at, str, pat))
		}
		if n, ok := s["minLength"].(float64); ok && len(str) < int(n) {
			errs = append(errs, fmt.Sprintf("%s: shorter than %v", at, n))
		}
		if s["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, str); err != nil {
				errs = append(errs, fmt.Sprintf("%s: not date-time: %v", at, err))
			}
		}
	}
	if obj, ok := v.(map[string]any); ok {
		props, _ := s["properties"].(map[string]any)
		req, _ := s["required"].([]any)
		for _, r := range req {
			if _, ok := obj[r.(string)]; !ok {
				errs = append(errs, fmt.Sprintf("%s: missing %s", at, r))
			}
		}
		for k, val := range obj {
			sub, ok := props[k].(map[string]any)
			if !ok {
				if s["additionalProperties"] == false {
					errs = append(errs, fmt.Sprintf("%s: unknown key %s", at, k))
				}
				continue
			}
			errs = append(errs, validateSchema(sub, val, at+"."+k)...)
		}
	}
	if arr, ok := v.([]any); ok {
		if items, ok := s["items"].(map[string]any); ok {
			for i, e := range arr {
				errs = append(errs, validateSchema(items, e, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	return errs
}

func typeMatches(types any, v any) bool {
	var list []any
	switch tt := types.(type) {
	case string:
		list = []any{tt}
	case []any:
		list = tt
	}
	for _, t := range list {
		switch t {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "integer", "number":
			if _, ok := v.(float64); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		}
	}
	return false
}
