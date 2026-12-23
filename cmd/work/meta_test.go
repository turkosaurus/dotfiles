package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexflint/go-arg"
)

// metaFixture writes a plan with one issue deliverable and one PR change
// item under dir's .work and returns the JSON `work meta get` prints.
func metaFixture(t *testing.T) (string, []byte) {
	t.Helper()
	tempWorkDir(t)
	dir, err := stubDir(splitFixture("").Issues[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	p := splitFixture(dir)
	p.Issues[0].Deliverable = []deliverable{{Text: "runbook"}}
	p.PRs[0].Change = []item{{Action: "retry", Jobs: []string{"test"}}}
	if err := writePlan(p); err != nil {
		t.Fatalf("write: %v", err)
	}
	var out bytes.Buffer
	if err := metaGet(dir, &out); err != nil {
		t.Fatalf("metaGet: %v", err)
	}
	return dir, out.Bytes()
}

// planFiles returns the bytes of meta.toml and review.toml under dir.
func planFiles(t *testing.T, dir string) string {
	t.Helper()
	meta, err := os.ReadFile(metaPath(dir))
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	review, _ := os.ReadFile(reviewPathFor(metaPath(dir)))
	return string(meta) + "\x00" + string(review)
}

func TestMetaPutUnchanged(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	var out bytes.Buffer
	if err := metaPut(dir, bytes.NewReader(js), &out); err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out.String())
	}
	if out.String() != "status=ok\n" {
		t.Errorf("output = %q, want only status=ok", out.String())
	}
	if planFiles(t, dir) != before {
		t.Errorf("files changed on no-op put")
	}
}

func TestMetaPutFlipDone(t *testing.T) {
	dir, js := metaFixture(t)
	// The first "done" in the JSON is the issue deliverable; target the
	// PR change item instead by editing after the "retry" action.
	i := bytes.Index(js, []byte(`"retry"`))
	if i < 0 {
		t.Fatalf("fixture JSON lacks retry item:\n%s", js)
	}
	edited := append(append([]byte{}, js[:i]...),
		bytes.Replace(js[i:], []byte(`"done": false`), []byte(`"done": true`), 1)...)
	var out bytes.Buffer
	if err := metaPut(dir, bytes.NewReader(edited), &out); err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out.String())
	}
	want := "target=pr[0].change[0].done\naction=set\nstatus=ok\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !p.PRs[0].Change[0].Done {
		t.Errorf("done not written")
	}
	if len(p.PRs[1].Comments) != 2 {
		t.Errorf("comments lost: %+v", p.PRs[1].Comments)
	}
}

func TestMetaPutAddDeliverable(t *testing.T) {
	dir, js := metaFixture(t)
	edited := bytes.Replace(js,
		[]byte(`"text": "runbook",`),
		[]byte(`"text": "runbook", "done": false}, {"text": "closes https://github.com/o/r/pull/2",`), 1)
	var out bytes.Buffer
	if err := metaPut(dir, bytes.NewReader(edited), &out); err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out.String())
	}
	want := "target=issue[0].deliverable[1]\naction=add\nstatus=ok\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(p.Issues[0].Deliverable) != 2 {
		t.Errorf("deliverables = %+v", p.Issues[0].Deliverable)
	}
}

func TestMetaPutRejects(t *testing.T) {
	cases := []struct {
		name     string
		old, new string
		reason   string
	}{
		{"unknown field", `"title": "t",`, `"title": "t", "bogus": 1,`, "bogus"},
		{"bad status", `"status": "working"`, `"status": "busy"`, "status"},
		{"empty action", `"action": "retry"`, `"action": ""`, "action"},
		{"malformed", `"title": "t",`, `"title": "t"`, "status=error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, js := metaFixture(t)
			before := planFiles(t, dir)
			edited := strings.Replace(string(js), tc.old, tc.new, 1)
			if edited == string(js) {
				t.Fatalf("fixture JSON lacks %q:\n%s", tc.old, js)
			}
			var out bytes.Buffer
			err := metaPut(dir, strings.NewReader(edited), &out)
			var ee exitError
			if !errors.As(err, &ee) || ee.code != 1 {
				t.Errorf("err = %v, want exitError{1}", err)
			}
			got := out.String()
			if !strings.HasPrefix(got, "status=error\nreason=") ||
				!strings.Contains(got, tc.reason) {
				t.Errorf("output = %q, want status=error with %q", got, tc.reason)
			}
			if planFiles(t, dir) != before {
				t.Errorf("files changed on rejected put")
			}
		})
	}
}

func TestReceiptsRemove(t *testing.T) {
	old := plan{Issues: []Issue{{URL: "a"}, {URL: "b"}}}
	got := receipts(old, plan{Issues: []Issue{{URL: "a"}}})
	want := []string{"target=issue[1]\naction=remove"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("receipts = %q, want %q", got, want)
	}
}

func TestMetaArgs(t *testing.T) {
	var a args
	parser, err := arg.NewParser(arg.Config{}, &a)
	if err != nil {
		t.Fatalf("parser: %v", err)
	}
	if err := parser.Parse([]string{"meta", "put", "-C", "/x"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if a.Meta == nil || a.Meta.Put == nil || a.Meta.Put.Dir != "/x" {
		t.Errorf("parsed %+v, want meta put -C /x", a.Meta)
	}
}

// putJSON runs metaPut on payload, which is built from the decoded `get`
// output after edit mutates it as a generic JSON tree.
func putJSON(t *testing.T, dir string, js []byte, edit func(map[string]any)) (string, error) {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal(js, &tree); err != nil {
		t.Fatalf("decode get output: %v", err)
	}
	edit(tree)
	payload, err := json.Marshal(tree)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	var out bytes.Buffer
	err = metaPut(dir, bytes.NewReader(payload), &out)
	return out.String(), err
}

// prTree returns pr[i] of a decoded plan tree.
func prTree(tree map[string]any, i int) map[string]any {
	return tree["pr"].([]any)[i].(map[string]any)
}

func TestMetaPutRefusesUnmigrated(t *testing.T) {
	dir := t.TempDir()
	p := splitFixture(dir)
	p.Path = filepath.Join(dir, legacyPlanFileName)
	if err := writePlan(p); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	before, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := metaPut(dir, strings.NewReader(`{"title":"t","status":"open"}`), &out); err == nil {
		t.Errorf("put into an unmigrated dir succeeded:\n%s", out.String())
	}
	if after, _ := os.ReadFile(p.Path); !bytes.Equal(after, before) {
		t.Errorf("legacy plan changed")
	}
	if _, err := os.Stat(filepath.Join(dir, workDirName)); !os.IsNotExist(err) {
		t.Errorf(".work created: %v", err)
	}
}

func TestMetaPutOmittedCommentsKept(t *testing.T) {
	dir, js := metaFixture(t)
	review := reviewPathFor(metaPath(dir))
	before, err := os.ReadFile(review)
	if err != nil {
		t.Fatalf("read review: %v", err)
	}
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		tree["title"] = "renamed"
		for i := range tree["pr"].([]any) {
			delete(prTree(tree, i), "comment")
		}
	})
	if err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out)
	}
	if out != "target=title\naction=set\nstatus=ok\n" {
		t.Errorf("output = %q", out)
	}
	after, err := os.ReadFile(review)
	if err != nil {
		t.Fatalf("reread review: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("review.toml changed:\n%s", after)
	}
}

func TestMetaPutDropPRWithComments(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		tree["pr"] = tree["pr"].([]any)[:1]
	})
	var ee exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Errorf("err = %v, want exitError{1}", err)
	}
	if !strings.HasPrefix(out, "status=error\nreason=") ||
		!strings.Contains(out, "https://github.com/o/r/pull/2") {
		t.Errorf("output = %q, want refusal naming the PR", out)
	}
	if planFiles(t, dir) != before {
		t.Errorf("files changed on refused put")
	}
}

func TestMetaPutCommentStatus(t *testing.T) {
	dir, js := metaFixture(t)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		c := prTree(tree, 1)["comment"].([]any)[0].(map[string]any)
		c["status"] = "done"
		c["reply"] = "fixed in abc123"
	})
	if err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out)
	}
	want := "target=pr[1].comment[0].reply\naction=set\n" +
		"target=pr[1].comment[0].status\naction=set\nstatus=ok\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	c := p.PRs[1].Comments[0]
	if c.Status != "done" || c.Reply != "fixed in abc123" || len(p.PRs[1].Comments) != 2 {
		t.Errorf("comments = %+v", p.PRs[1].Comments)
	}
}

func TestMetaPutBadCommentStatus(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		c := prTree(tree, 1)["comment"].([]any)[0].(map[string]any)
		c["status"] = "working"
	})
	if err == nil || !strings.Contains(out, "pr[1].comment[0].status") {
		t.Errorf("err = %v, output = %q; want status rejection", err, out)
	}
	if planFiles(t, dir) != before {
		t.Errorf("files changed on rejected put")
	}
}

func TestMetaPutExplicitEmptyComments(t *testing.T) {
	dir, js := metaFixture(t)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		prTree(tree, 1)["comment"] = []any{}
	})
	if err != nil {
		t.Fatalf("metaPut: %v\n%s", err, out)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(p.PRs[1].Comments) != 0 {
		t.Errorf("explicit empty comment list not applied: %+v", p.PRs[1].Comments)
	}
}
