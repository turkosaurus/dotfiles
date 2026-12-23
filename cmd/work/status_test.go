package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrintPlanStatusChecklists(t *testing.T) {
	p := plan{
		Title:  "t",
		Status: statusWorking,
		Issues: []Issue{{
			URL:   "https://github.com/o/r/issues/1",
			Title: "issue",
			Deliverable: []deliverable{
				{Text: "runbook page", Done: true},
				{Text: "closes https://github.com/o/r/pull/2"},
			},
			Deploy: []item{{
				Action:       "apply terraform",
				Confirmation: "health returns 419",
				Jobs:         []string{"plan", "apply"},
			}},
		}},
		PRs: []PR{{
			URL:   "https://github.com/o/r/pull/2",
			Title: "pr",
			Change: []item{
				{Action: "retry probe", Done: true},
			},
		}},
	}
	var out bytes.Buffer
	if err := printPlanStatus(&out, p, nil); err != nil {
		t.Fatalf("printPlanStatus: %v", err)
	}
	got := out.String()
	want := strings.Join([]string{
		"https://github.com/o/r/issues/1",
		"  [x] runbook page",
		"  [ ] closes https://github.com/o/r/pull/2",
		"  [ ] apply terraform  (confirm: health returns 419)  jobs: plan, apply",
	}, "\n")
	if !strings.Contains(got, want) {
		t.Errorf("issue checklist missing\n got:\n%s\nwant:\n%s", got, want)
	}
	want = "https://github.com/o/r/pull/2\n  [x] retry probe\n"
	if !strings.Contains(got, want) {
		t.Errorf("pr checklist missing\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrintPlanStatusNoChecklists(t *testing.T) {
	p := plan{
		Title:  "t",
		Issues: []Issue{{URL: "https://github.com/o/r/issues/1", Title: "i"}},
		PRs:    []PR{{URL: "https://github.com/o/r/pull/2", Title: "p"}},
	}
	var out bytes.Buffer
	if err := printPlanStatus(&out, p, nil); err != nil {
		t.Fatalf("printPlanStatus: %v", err)
	}
	if strings.Contains(out.String(), "[ ]") || strings.Contains(out.String(), "[x]") {
		t.Errorf("legacy plan rendered checkboxes:\n%s", out.String())
	}
}

func TestReviewEditPath(t *testing.T) {
	dir := t.TempDir()
	got, err := reviewEditPath(metaPath(dir))
	if err != nil || got != filepath.Join(dir, workDirName, reviewFileName) {
		t.Errorf("reviewEditPath(meta) = %q, %v", got, err)
	}
	_, err = reviewEditPath(filepath.Join(dir, legacyPlanFileName))
	if !errors.Is(err, errUnmigrated) {
		t.Errorf("reviewEditPath(legacy) err = %v", err)
	}
}

func TestFindBrokenPlansNamesReview(t *testing.T) {
	tempWorkDir(t)

	dir := filepath.Join(defaultWorkDir, "repo", "branch")
	if err := writePlan(splitFixture(dir)); err != nil {
		t.Fatalf("write: %v", err)
	}
	review := filepath.Join(dir, workDirName, reviewFileName)
	if err := os.WriteFile(review, []byte("[[pr]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken, err := findBrokenPlans()
	if err != nil {
		t.Fatalf("findBrokenPlans: %v", err)
	}
	if len(broken) != 1 || broken[0].path != review {
		t.Fatalf("broken = %+v, want one entry for %s", broken, review)
	}
	if !strings.Contains(broken[0].err.Error(), review) {
		t.Errorf("message %q does not name %s", broken[0].err, review)
	}
}

func TestPrintReady(t *testing.T) {
	var out bytes.Buffer
	printReady(&out, []string{"https://github.com/o/r/issues/1"})
	if out.String() != "\nready to close: https://github.com/o/r/issues/1\n" {
		t.Errorf("output = %q", out.String())
	}
	out.Reset()
	printReady(&out, nil)
	if out.Len() != 0 {
		t.Errorf("printed %q with nothing ready", out.String())
	}
}

func TestStatusShowsStubChecklist(t *testing.T) {
	tempWorkDir(t)
	stubWith(t, deliverable{Text: "runbook", Done: true})
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue, Title: "probe"}}})
	var out bytes.Buffer
	if err := printStatus(&out, wt); err != nil {
		t.Fatal(err)
	}
	want := fsIssue + "\n  (stub engineering:4400)\n  [x] runbook\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("status:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestIssueStubPath(t *testing.T) {
	tempWorkDir(t)
	stub, _ := stubWith(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, Issues: []Issue{{URL: fsIssue}}})
	if got, err := issueStubPath(wt); err != nil || got != metaPath(stub) {
		t.Errorf("issueStubPath(worktree) = %q, %v", got, err)
	}
	if got, err := issueStubPath(stub); err != nil || got != metaPath(stub) {
		t.Errorf("issueStubPath(stub) = %q, %v", got, err)
	}
	bare := filepath.Join(defaultWorkDir, "cloud", "bare")
	writeMeta(t, bare, plan{Title: "bare", Status: statusOpen})
	if _, err := issueStubPath(bare); err == nil || !strings.Contains(err.Error(), "no issue") {
		t.Errorf("no issue: err = %v", err)
	}
	other := "https://github.com/o/cloud/issues/9"
	nostub := filepath.Join(defaultWorkDir, "cloud", "nostub")
	writeMeta(t, nostub, plan{Title: "x", Status: statusOpen, Issues: []Issue{{URL: other}}})
	if _, err := issueStubPath(nostub); err == nil || !strings.Contains(err.Error(), "work new "+other) {
		t.Errorf("no stub: err = %v", err)
	}
}
