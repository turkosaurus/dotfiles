package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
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
				assert.Error(t, err, "got (%q, %d)", gotOwner, gotNumber)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOwner, gotOwner)
			assert.Equal(t, tc.wantNumber, gotNumber)
		})
	}
}

func TestBuildStatusLookup(t *testing.T) {
	in := map[string][]string{
		"  OPEN  ": {"  In Sprint  ", "Todo"},
		"WORKING":  {"In progress"},
		"waiting":  {"In Review"},
	}
	want := map[string]plan.Status{
		"in sprint":   plan.StatusOpen,
		"todo":        plan.StatusOpen,
		"in progress": plan.StatusWorking,
		"in review":   plan.StatusWaiting,
	}
	assert.Equal(t, want, buildStatusLookup(in))
}

func TestSortedIgnoredCols(t *testing.T) {
	in := map[string]int{
		"Backlog":      20,
		"Epics":        5,
		"Needs Triage": 5,
		"Done":         1,
	}
	// Highest count first; ties break alphabetically.
	want := []string{"Backlog×20", "Epics×5", "Needs Triage×5", "Done×1"}
	assert.Equal(t, want, sortedIgnoredCols(in))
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
		items: []gh.ProjectItem{{
			Title:     "Staging returns 419",
			Status:    col,
			Content:   gh.ProjectItemContent{URL: testIssue, Title: "Staging returns 419", Type: "Issue"},
			SprintEnd: end,
		}},
	}
	out, actions, err := planSprint(r, false)
	require.NoError(t, err, "planSprint")
	require.Zero(t, applySprint(actions, &out), "applySprint failures: %v", out)
}

func TestSprintCreatesStub(t *testing.T) {
	w := tempWorkDir(t)
	end := time.Date(2026, 12, 30, 0, 0, 0, 0, time.Local)
	runTestSprint(t, "In Progress", end)

	stub := filepath.Join(w, "engineering", "4400")
	p, err := plan.Read(plan.MetaPath(stub))
	require.NoError(t, err, "read stub")
	want := []plan.Issue{{
		URL:     testIssue,
		Title:   "Staging returns 419",
		Project: plan.IssueProject{URL: testProject, Status: "In Progress"},
	}}
	assert.Equal(t, want, p.Issues)
	assert.Equal(t, plan.StatusWorking, p.Status)
	assert.True(t, p.Due.Equal(end), "due = %v, want %v", p.Due, end)
	assert.NoDirExists(t, filepath.Join(w, plan.LegacyTaskDir), "task dir created")
}

func TestSprintPrefersStub(t *testing.T) {
	w := tempWorkDir(t)
	wt := filepath.Join(w, "engineering", "aaa-branch")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "b", Status: plan.StatusOpen, Issues: []plan.Issue{{URL: testIssue}}})
	before, err := os.ReadFile(plan.MetaPath(wt))
	require.NoError(t, err)
	stub, err := plan.NewStub(plan.Issue{URL: testIssue, Title: "Staging returns 419"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	runTestSprint(t, "In Progress", time.Time{})

	p, err := plan.Read(stub.Path)
	require.NoError(t, err, "read stub")
	assert.Equal(t, plan.StatusWorking, p.Status, "stub status")
	after, err := os.ReadFile(plan.MetaPath(wt))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "worktree plan changed")
}

func TestTrackedPlansRank(t *testing.T) {
	w := tempWorkDir(t)
	stub, err := plan.NewStub(plan.Issue{URL: testIssue}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	// A worktree started from the stub shares the issue; the stub wins.
	wt := filepath.Join(w, "engineering", "aaa-branch")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "b", Status: plan.StatusWorking, Issues: []plan.Issue{{URL: testIssue}}})
	tracked, err := trackedPlans()
	require.NoError(t, err)
	got := tracked[testIssue]
	require.NotNil(t, got, "no tracked plan for %s", testIssue)
	assert.Equal(t, stub.Path, got.Path)
}

func TestSprintSkipsPRItems(t *testing.T) {
	w := tempWorkDir(t)
	r := sprintFetchResult{
		config: config{Sprint: sprintConfig{
			ProjectURL:   testProject,
			StatusFields: map[string][]string{"open": {"Todo"}},
		}},
		items: []gh.ProjectItem{{
			Status:  "Todo",
			Content: gh.ProjectItemContent{URL: "https://github.com/o/cloud/pull/5", Title: "pr", Type: "PullRequest"},
		}},
	}
	out, actions, err := planSprint(r, false)
	require.NoError(t, err, "planSprint")
	assert.Zero(t, applySprint(actions, &out), "applySprint failures")
	entries, _ := os.ReadDir(w)
	assert.Empty(t, entries, "work dir not empty")
}

func TestSprintClosedIssueClosesPlan(t *testing.T) {
	tempWorkDir(t)
	stub, err := plan.NewStub(plan.Issue{URL: testIssue, Title: "Staging returns 419"}, plan.StatusWorking, time.Time{})
	require.NoError(t, err)
	r := sprintFetchResult{
		config: config{Sprint: sprintConfig{
			ProjectURL:   testProject,
			StatusFields: map[string][]string{"working": {"In Progress"}},
		}},
		items: []gh.ProjectItem{{
			Status:  "In Progress",
			Closed:  true,
			Content: gh.ProjectItemContent{URL: testIssue, Title: "Staging returns 419", Type: "Issue"},
		}},
	}
	out, actions, err := planSprint(r, false)
	require.NoError(t, err, "planSprint")
	require.Zero(t, applySprint(actions, &out), "applySprint failures")
	p, err := plan.Read(stub.Path)
	require.NoError(t, err)
	assert.Equal(t, plan.StatusClosed, p.Status)
}
