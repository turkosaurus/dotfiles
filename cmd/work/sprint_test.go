package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseProjectURL(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantOwner  string
		wantNumber int
		wantErr    bool
	}{
		{"org", "https://github.com/orgs/acme/projects/127", "acme", 127, false},
		{"user", "https://github.com/users/alice/projects/3", "alice", 3, false},
		{"trailing slash", "https://github.com/orgs/x/projects/9/", "x", 9, false},
		{"missing number", "https://github.com/orgs/x/projects/", "", 0, true},
		{"garbage", "not-a-url", "", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOwner, gotNumber, err := parseProjectURL(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Errorf("expected error, got (%q, %d)", gotOwner, gotNumber)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotOwner != tc.wantOwner || gotNumber != tc.wantNumber {
				t.Errorf("got (%q, %d), want (%q, %d)", gotOwner, gotNumber, tc.wantOwner, tc.wantNumber)
			}
		})
	}
}

func TestBuildStatusLookup(t *testing.T) {
	in := map[string][]string{
		"open":    {"In Sprint", "Todo"},
		"working": {"In Progress"},
		"waiting": {"In Review"},
	}
	got := buildStatusLookup(in)
	want := map[string]statusKind{
		"in sprint":   statusOpen,
		"todo":        statusOpen,
		"in progress": statusWorking,
		"in review":   statusWaiting,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestBuildStatusLookupCaseAndSpace(t *testing.T) {
	in := map[string][]string{
		"  OPEN  ": {"  In Sprint  "},
		"WORKING":  {"In progress"},
	}
	got := buildStatusLookup(in)
	if got["in sprint"] != statusOpen {
		t.Errorf("case-insensitive remote lookup failed: %v", got)
	}
	if got["in progress"] != statusWorking {
		t.Errorf("case-insensitive remote lookup failed: %v", got)
	}
}

func TestSortedIgnoredCols(t *testing.T) {
	in := map[string]int{
		"Backlog":      20,
		"Epics":        5,
		"Needs Triage": 5,
		"Done":         1,
	}
	got := sortedIgnoredCols(in)
	// Highest count first; ties break alphabetically.
	want := []string{"Backlog×20", "Epics×5", "Needs Triage×5", "Done×1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

const (
	testProject = "https://github.com/orgs/o/projects/1"
	testIssue   = "https://github.com/o/engineering/issues/4400"
)

// runTestSprint plans and applies one board item in column col.
func runTestSprint(t *testing.T, col string, end time.Time) {
	t.Helper()
	r := sprintFetchResult{
		config: config{Sprint: sprintConfig{
			ProjectURL: testProject,
			StatusFields: map[string][]string{
				"open":    {"Todo"},
				"working": {"In Progress"},
			},
		}},
		items: []projectItem{{
			Title:     "Staging returns 419",
			Status:    col,
			Content:   projectItemContent{URL: testIssue, Title: "Staging returns 419", Type: "Issue"},
			SprintEnd: end,
		}},
	}
	out, actions, err := planSprint(r, false)
	if err != nil {
		t.Fatalf("planSprint: %v", err)
	}
	if failed := applySprint(actions, &out); failed != 0 {
		t.Fatalf("applySprint: %d failed: %v", failed, out)
	}
}

// writeTaskFile writes an abandoned legacy task file tracking testIssue.
func writeTaskFile(t *testing.T, status statusKind) string {
	t.Helper()
	dir := filepath.Join(defaultWorkDir, legacyTaskDirName, string(status))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := defaultPlan("task")
	p.Status = status
	p.Issues = []Issue{{URL: testIssue, Title: "Staging returns 419"}}
	p.Path = filepath.Join(dir, "1.toml")
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	return p.Path
}

func TestSprintCreatesStub(t *testing.T) {
	w := tempWorkDir(t)
	end := time.Date(2026, 12, 30, 0, 0, 0, 0, time.Local)
	runTestSprint(t, "In Progress", end)

	stub := filepath.Join(w, "engineering", "4400")
	p, err := readPlan(metaPath(stub))
	if err != nil {
		t.Fatalf("read stub: %v", err)
	}
	want := []Issue{{
		URL:     testIssue,
		Title:   "Staging returns 419",
		Project: IssueProject{URL: testProject, Status: "In Progress"},
	}}
	if !reflect.DeepEqual(p.Issues, want) || p.Status != statusWorking || !p.Due.Equal(end) {
		t.Errorf("stub = %+v", p)
	}
	if _, err := os.Stat(filepath.Join(w, legacyTaskDirName)); !os.IsNotExist(err) {
		t.Errorf("task dir created: %v", err)
	}
}

func TestSprintIgnoresTaskFiles(t *testing.T) {
	w := tempWorkDir(t)
	task := writeTaskFile(t, statusOpen)
	before, err := os.ReadFile(task)
	if err != nil {
		t.Fatal(err)
	}
	runTestSprint(t, "In Progress", time.Time{})

	if after, err := os.ReadFile(task); err != nil || string(after) != string(before) {
		t.Errorf("task file changed: %v", err)
	}
	if _, err := os.Stat(metaPath(filepath.Join(w, "engineering", "4400"))); err != nil {
		t.Errorf("stub not created for a task-tracked item: %v", err)
	}
}

func TestSprintPrefersStub(t *testing.T) {
	w := tempWorkDir(t)
	wt := filepath.Join(w, "engineering", "aaa-branch")
	writeMeta(t, wt, plan{Title: "b", Status: statusOpen, Issues: []Issue{{URL: testIssue}}})
	before, err := os.ReadFile(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}
	stub, err := newStub(Issue{URL: testIssue, Title: "Staging returns 419"}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	runTestSprint(t, "In Progress", time.Time{})

	p, err := readPlan(stub.Path)
	if err != nil {
		t.Fatalf("read stub: %v", err)
	}
	if p.Status != statusWorking {
		t.Errorf("stub status = %s, want working", p.Status)
	}
	if after, err := os.ReadFile(metaPath(wt)); err != nil || string(after) != string(before) {
		t.Errorf("worktree plan changed: %v", err)
	}
}

func TestTrackedPlansRank(t *testing.T) {
	w := tempWorkDir(t)
	stub, err := newStub(Issue{URL: testIssue}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	// A worktree started from the stub shares the issue; the stub wins.
	wt := filepath.Join(w, "engineering", "aaa-branch")
	writeMeta(t, wt, plan{Title: "b", Status: statusWorking, Issues: []Issue{{URL: testIssue}}})
	tracked, err := trackedPlans()
	if err != nil {
		t.Fatal(err)
	}
	if got := tracked[testIssue]; got == nil || got.Path != stub.Path {
		t.Errorf("tracked = %+v, want stub %s", got, stub.Path)
	}
}

func TestSprintSkipsPRItems(t *testing.T) {
	w := tempWorkDir(t)
	r := sprintFetchResult{
		config: config{Sprint: sprintConfig{
			ProjectURL:   testProject,
			StatusFields: map[string][]string{"open": {"Todo"}},
		}},
		items: []projectItem{{
			Status:  "Todo",
			Content: projectItemContent{URL: "https://github.com/o/cloud/pull/5", Title: "pr", Type: "PullRequest"},
		}},
	}
	out, actions, err := planSprint(r, false)
	if err != nil {
		t.Fatalf("planSprint: %v", err)
	}
	if failed := applySprint(actions, &out); failed != 0 {
		t.Errorf("applySprint failed %d", failed)
	}
	if entries, _ := os.ReadDir(w); len(entries) != 0 {
		t.Errorf("work dir not empty: %v", entries)
	}
}
