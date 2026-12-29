package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// TestLegacyPlanUntouched covers a dir holding only a legacy plan.toml:
// every entry point reports or refuses it, and none reads or writes it.
func TestLegacyPlanUntouched(t *testing.T) {
	w := tempWorkDir(t)
	fixedTrashTime(t)
	noGitHub(t, nil)
	dir := filepath.Join(w, "cloud", "old")
	legacy := filepath.Join(dir, plan.LegacyFile)
	p := plan.Plan{Title: "old", Status: plan.StatusWorking, Path: legacy,
		PRs: []plan.PR{{URL: fsPR, Change: []plan.Item{{Action: "one"}}}}}
	require.NoError(t, plan.Write(p))
	data, err := os.ReadFile(legacy)
	require.NoError(t, err)

	wts, err := listWorktrees()
	require.NoError(t, err, "listWorktrees")
	require.Len(t, wts, 1, "listWorktrees")
	require.True(t, wts[0].Unmigrated, "listWorktrees = %+v", wts)
	assert.Equal(t, wts, unmigrated(wts), "unmigrated")
	items, err := loadInventory(true, true)
	if assert.NoError(t, err, "loadInventory") {
		assert.Empty(t, items, "unmigrated dir in inventory")
	}
	broken, err := findBrokenPlans()
	if assert.NoError(t, err, "findBrokenPlans") {
		assert.Empty(t, broken, "findBrokenPlans read the legacy plan")
	}
	paths, err := plan.Glob()
	if assert.NoError(t, err, "plan.Glob") {
		assert.Empty(t, paths, "plan.Glob")
	}
	fs := footerSyncer(io.Discard)
	fs.Store = bodies{}
	_, _, err = fs.Fetch([]string{dir}, nil)
	require.NoError(t, err)
	created, err := ensurePlanFile(dir, "old")
	require.ErrorIs(t, err, plan.ErrUnmigrated, "ensurePlanFile")
	assert.False(t, created, "ensurePlanFile created")
	_, err = reviewEditPath(legacy)
	require.ErrorIs(t, err, plan.ErrUnmigrated, "reviewEditPath")
	put := strings.NewReader(`{"title":"t","status":"open"}`)
	_, err = applyMetaPut(dir, put)
	require.Error(t, err, "metaPut into an unmigrated dir succeeded")
	got, err := preserveStale(worktree{Path: dir, Repo: "cloud", Branch: "old"})
	if assert.NoError(t, err, "preserveStale") {
		assert.Empty(t, got.dir, "preserveStale; want no-op")
	}

	after, err := os.ReadFile(legacy)
	if assert.NoError(t, err, "legacy plan") {
		assert.Equal(t, string(data), string(after), "legacy plan changed")
	}
	for _, d := range []string{
		filepath.Join(dir, plan.DirName),
		filepath.Join(w, plan.LegacyTaskDir),
	} {
		assert.NoDirExists(t, d, "%s created", d)
		assert.NoFileExists(t, d, "%s created", d)
	}
}

// writeTaskFile writes an abandoned legacy task file tracking testIssue.
func writeTaskFile(t *testing.T, status plan.Status) string {
	t.Helper()
	dir := filepath.Join(defaultWorkDir, plan.LegacyTaskDir, string(status))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	p := plan.New("task")
	p.Status = status
	p.Issues = []plan.Issue{{URL: testIssue, Title: "Staging returns 419"}}
	p.Path = filepath.Join(dir, "1.toml")
	require.NoError(t, plan.Write(p))
	return p.Path
}

func TestLegacyTaskDirNeverRead(t *testing.T) {
	w := tempWorkDir(t)
	tasks := filepath.Join(w, plan.LegacyTaskDir, "open")
	require.NoError(t, os.MkdirAll(tasks, 0o755))
	// Unreadable: any open of it fails, and garbage: any parse fails.
	task := filepath.Join(tasks, "1.toml")
	require.NoError(t, os.WriteFile(task, []byte("[[not toml"), 0o000))
	wts, err := listWorktrees()
	if assert.NoError(t, err, "listWorktrees") {
		assert.Empty(t, wts, "listWorktrees")
	}
	broken, err := findBrokenPlans()
	if assert.NoError(t, err, "findBrokenPlans") {
		assert.Empty(t, broken, "findBrokenPlans")
	}
	tracked, err := trackedPlans()
	if assert.NoError(t, err, "trackedPlans") {
		assert.Empty(t, tracked, "trackedPlans")
	}
	paths, err := plan.Glob()
	if assert.NoError(t, err, "plan.Glob") {
		assert.Empty(t, paths, "plan.Glob")
	}
}

func TestLegacySprintIgnoresTaskFiles(t *testing.T) {
	w := tempWorkDir(t)
	task := writeTaskFile(t, plan.StatusOpen)
	before, err := os.ReadFile(task)
	require.NoError(t, err)
	runTestSprint(t, "In Progress", time.Time{})

	after, err := os.ReadFile(task)
	if assert.NoError(t, err, "task file") {
		assert.Equal(t, string(before), string(after), "task file changed")
	}
	assert.FileExists(t, plan.MetaPath(filepath.Join(w, "engineering", "4400")),
		"stub not created for a task-tracked item")
}
