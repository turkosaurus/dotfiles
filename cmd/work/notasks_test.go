package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadPlanRefusesTasks(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, workDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("title = 'x'\nstatus = 'open'\ntasks = ['follow up']\n")
	if err := os.WriteFile(metaPath(dir), body, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readPlan(metaPath(dir))
	if err == nil || !strings.Contains(err.Error(), metaPath(dir)) ||
		!strings.Contains(err.Error(), "tasks[] is no longer supported: run ~/w/.work-migrate.sh") {
		t.Fatalf("readPlan = %v", err)
	}
	// Nothing that reads first can write over it.
	var out bytes.Buffer
	if err := metaPut(dir, strings.NewReader(`{"title":"x","status":"open"}`), &out); err == nil {
		t.Errorf("meta put wrote over a plan with tasks")
	}
	if got, _ := os.ReadFile(metaPath(dir)); !bytes.Equal(got, body) {
		t.Errorf("plan changed:\n%s", got)
	}
}

func TestReadPlanAllowsEmptyTasksAndUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, workDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	// Every meta.toml written before this change carries `tasks = []`;
	// it holds nothing to lose. Other unknown keys stay ignored.
	body := []byte("title = 'x'\nstatus = 'open'\ntasks = []\nbogus = 1\n")
	if err := os.WriteFile(metaPath(dir), body, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil || p.Title != "x" {
		t.Fatalf("readPlan = %+v, %v", p, err)
	}
	p.Path = metaPath(dir)
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(metaPath(dir)); bytes.Contains(got, []byte("tasks")) {
		t.Errorf("tasks key written back:\n%s", got)
	}
}

func TestSprintClosedIssueClosesPlan(t *testing.T) {
	tempWorkDir(t)
	stub, err := newStub(Issue{URL: testIssue, Title: "Staging returns 419"}, statusWorking, timeZero)
	if err != nil {
		t.Fatal(err)
	}
	r := sprintFetchResult{
		config: config{Sprint: sprintConfig{
			ProjectURL:   testProject,
			StatusFields: map[string][]string{"working": {"In Progress"}},
		}},
		items: []projectItem{{
			Status:  "In Progress",
			Closed:  true,
			Content: projectItemContent{URL: testIssue, Title: "Staging returns 419", Type: "Issue"},
		}},
	}
	out, actions, err := planSprint(r, false)
	if err != nil {
		t.Fatalf("planSprint: %v", err)
	}
	if failed := applySprint(actions, &out); failed != 0 {
		t.Fatalf("applySprint: %d failed", failed)
	}
	p, err := readPlan(stub.Path)
	if err != nil || p.Status != statusClosed {
		t.Errorf("stub = %+v, %v; want closed", p, err)
	}
}
