package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixedTrashTime pins the .trash timestamp for the test.
func fixedTrashTime(t *testing.T) string {
	t.Helper()
	saved := trashNow
	t.Cleanup(func() { trashNow = saved })
	trashNow = func() time.Time { return time.Date(2026, 12, 22, 9, 30, 5, 0, time.UTC) }
	return "20261222-093005"
}

func TestPreservePendingBacksUpOnly(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	dir := filepath.Join(w, "cloud", "probe")
	writeMeta(t, dir, plan{
		Title:  "probe",
		Status: statusClosed,
		Issues: []Issue{{URL: "https://github.com/o/lab/issues/7", Title: "lab issue"}},
	})
	before, err := os.ReadFile(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(dir, workDirName, "deploy.log")
	if err := os.WriteFile(job, []byte("ran\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trash, err := preservePending(worktree{Path: dir, Repo: "cloud", Branch: "probe"})
	if err != nil {
		t.Fatalf("preservePending: %v", err)
	}
	wantTrash := filepath.Join(w, trashDirName, "cloud", "probe-"+stamp)
	if trash != wantTrash {
		t.Errorf("trash = %q, want %q", trash, wantTrash)
	}
	for _, name := range []string{metaFileName, "deploy.log"} {
		src, _ := os.ReadFile(filepath.Join(dir, workDirName, name))
		dst, err := os.ReadFile(filepath.Join(wantTrash, workDirName, name))
		if err != nil || !bytes.Equal(src, dst) {
			t.Errorf("%s not copied to trash (err %v)", name, err)
		}
	}
	if stubExists() {
		t.Errorf("stub created on removal")
	}
	if after, _ := os.ReadFile(metaPath(dir)); !bytes.Equal(after, before) {
		t.Errorf("worktree plan changed")
	}
}

func TestPreservePendingToTrash(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	dir := filepath.Join(w, "cloud", "chore")
	p := splitFixture(dir)
	p.Issues = nil
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(dir, workDirName, "deploy.sh")
	if err := os.WriteFile(job, []byte("#!/usr/bin/env bash\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := worktree{Path: dir, Repo: "cloud", Branch: "turk/chore"}
	got, err := preservePending(wt)
	if err != nil {
		t.Fatalf("preservePending: %v", err)
	}
	want := filepath.Join(w, trashDirName, "cloud", "turk-chore-"+stamp)
	if got != want {
		t.Errorf("preservePending = %q; want trash %q", got, want)
	}
	for _, name := range []string{metaFileName, reviewFileName, "deploy.sh"} {
		src, _ := os.ReadFile(filepath.Join(dir, workDirName, name))
		dst, err := os.ReadFile(filepath.Join(want, workDirName, name))
		if err != nil || !bytes.Equal(src, dst) {
			t.Errorf("%s not copied (err %v)", name, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(want, workDirName, "deploy.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("job mode not kept: %v", err)
	}
	// The copy is restorable: it reads back as the same plan.
	back, err := readPlan(metaPath(want))
	if err != nil || len(back.PRs[1].Comments) != 2 {
		t.Errorf("trash copy unreadable: %+v, %v", back, err)
	}
	// Trash never shows up as a worktree or stub.
	wts, err := listWorktrees()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range wts {
		if strings.Contains(x.Path, trashDirName) {
			t.Errorf("trash listed: %s", x.Path)
		}
	}
}

func TestPreservePendingEmptyPlan(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	dir := filepath.Join(w, "cloud", "idle")
	writeMeta(t, dir, plan{Title: "idle", Status: statusOpen})
	trash, err := preservePending(worktree{Path: dir, Repo: "cloud", Branch: "idle"})
	want := filepath.Join(w, trashDirName, "cloud", "idle-"+stamp)
	if err != nil || trash != want {
		t.Errorf("preservePending = %q, %v; want backup at %s", trash, err, want)
	}
}

func TestPreservePendingNothingToCopy(t *testing.T) {
	w := tempWorkDir(t)
	dir := filepath.Join(w, "cloud", "bare")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	trash, err := preservePending(worktree{Path: dir, Repo: "cloud", Branch: "bare"})
	if err != nil || trash != "" {
		t.Errorf("preservePending = %q, %v; want nothing", trash, err)
	}
	if _, err := os.Stat(filepath.Join(w, trashDirName)); !os.IsNotExist(err) {
		t.Errorf("trash created with nothing to copy: %v", err)
	}
}

func TestPreserveStaleUnmigrated(t *testing.T) {
	w := tempWorkDir(t)
	fixedTrashTime(t)
	dir := filepath.Join(w, "myrepo", "husk")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, legacyPlanFileName)
	p := plan{Title: "stale", Status: statusOpen, Path: legacy,
		PRs: []PR{{URL: "https://github.com/o/cloud/pull/1", Change: []item{{Action: "one"}}}}}
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	// A plan.toml-only dir is never read or written.
	got, err := preserveStale(worktree{Path: dir, Repo: "myrepo", Branch: "husk"})
	if err != nil || got != "" {
		t.Errorf("preserveStale = %q, %v; want no-op", got, err)
	}
	if after, err := os.ReadFile(legacy); err != nil || !bytes.Equal(after, data) {
		t.Errorf("legacy plan changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w, legacyTaskDirName)); !os.IsNotExist(err) {
		t.Errorf("task dir created: %v", err)
	}
}

func TestNewTitleRefused(t *testing.T) {
	err := runNew(&newCmd{Arg: "some idea"})
	if err == nil || !strings.Contains(err.Error(), "open an issue, then work new <issue-url>") {
		t.Errorf("err = %v", err)
	}
}

// fakeRemove swaps removeWorktree for one that records each removal and
// whether the worktree's trash copy (with want inside .work/) existed at
// that moment. The worktree dir itself is left in place.
func fakeRemove(t *testing.T, stamp string, want string) *[]string {
	t.Helper()
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	var removed []string
	removeWorktree = func(wt worktree) error {
		trash := filepath.Join(defaultWorkDir, trashDirName, wt.Repo, branchSlug(wt.Branch)+"-"+stamp)
		if _, err := os.Stat(filepath.Join(trash, workDirName, want)); err != nil {
			t.Errorf("%s removed before its trash copy existed: %v", wt, err)
		}
		removed = append(removed, wt.Path)
		return nil
	}
	return &removed
}

// removalFixture writes a worktree cloud/<branch> with a job script and,
// when issue is set, the lab/7 issue.
func removalFixture(t *testing.T, branch string, issue bool) worktree {
	t.Helper()
	dir := filepath.Join(defaultWorkDir, "cloud", branch)
	p := plan{Title: branch, Status: statusWorking}
	if issue {
		p.Issues = []Issue{{URL: "https://github.com/o/lab/issues/7", Title: "lab issue"}}
	}
	writeMeta(t, dir, p)
	if err := os.WriteFile(filepath.Join(dir, workDirName, "job.sh"), []byte("#!/usr/bin/env bash\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return worktree{Path: dir, Repo: "cloud", Branch: branch}
}

// stubExists reports whether the lab/7 stub exists.
func stubExists() bool {
	_, err := os.Stat(filepath.Join(defaultWorkDir, "lab", "7"))
	return err == nil
}

func withYes(t *testing.T) {
	t.Helper()
	saved := confirmYes
	t.Cleanup(func() { confirmYes = saved })
	confirmYes = true
}

func TestRmBacksUpWithoutStub(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "probe", true)
	removed := fakeRemove(t, stamp, "job.sh")
	if err := processRm(inventoryItem{Worktree: &wt, PRIndex: -1}); err != nil {
		t.Fatalf("processRm: %v", err)
	}
	if len(*removed) != 1 || stubExists() {
		t.Errorf("removed = %v, stub = %v", *removed, stubExists())
	}
}

func TestRmNamedConfirms(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "probe", false)
	removed := fakeRemove(t, stamp, "job.sh")
	saved := decideRm
	t.Cleanup(func() { decideRm = saved })
	var asked []string
	answer := false
	decideRm = func(w worktree) bool { asked = append(asked, w.Path); return answer }
	if err := runRm(&rmCmd{Name: "cloud/probe"}); err == nil || len(*removed) != 0 {
		t.Errorf("declined rm: err=%v removed=%v", err, *removed)
	}
	answer = true
	if err := runRm(&rmCmd{Name: "cloud/probe"}); err != nil || len(*removed) != 1 {
		t.Errorf("confirmed rm: err=%v removed=%v", err, *removed)
	}
	if len(asked) != 2 || asked[0] != wt.Path {
		t.Errorf("asked = %v", asked)
	}
}

func TestCleanBacksUp(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "merged", true)
	removed := fakeRemove(t, stamp, "job.sh")
	if err := cleanRemove(wt); err != nil {
		t.Fatalf("cleanRemove: %v", err)
	}
	if len(*removed) != 1 || stubExists() {
		t.Errorf("removed = %v, stub = %v", *removed, stubExists())
	}
}

func TestMergeCleanupBacksUp(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "folded", true)
	removed := fakeRemove(t, stamp, "job.sh")
	if err := closeMergedItem(inventoryItem{Worktree: &wt, PRIndex: -1}); err != nil {
		t.Fatalf("closeMergedItem: %v", err)
	}
	if len(*removed) != 1 {
		t.Errorf("removed = %v", *removed)
	}
	if stubExists() {
		t.Errorf("merge cleanup made a stub")
	}
}

func TestAutoCloseBacksUp(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "done", false)
	removed := fakeRemove(t, stamp, "job.sh")
	if err := closeMergedWorktree(wt, "merged"); err != nil {
		t.Fatalf("closeMergedWorktree: %v", err)
	}
	if len(*removed) != 1 {
		t.Errorf("removed = %v", *removed)
	}
}

func TestBrokenPlanBackedUp(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "broken", false)
	if err := os.WriteFile(metaPath(wt.Path), []byte("title = [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed := fakeRemove(t, stamp, metaFileName)
	if err := processRm(inventoryItem{Worktree: &wt, PRIndex: -1}); err != nil {
		t.Fatalf("processRm: %v", err)
	}
	if len(*removed) != 1 {
		t.Errorf("removed = %v", *removed)
	}
	trash := filepath.Join(defaultWorkDir, trashDirName, "cloud", "broken-"+stamp)
	if got, err := os.ReadFile(metaPath(trash)); err != nil || string(got) != "title = [\n" {
		t.Errorf("broken plan not copied byte-identical: %q, %v", got, err)
	}
}

func TestBackupFailureAbortsRemoval(t *testing.T) {
	w := tempWorkDir(t)
	fixedTrashTime(t)
	// A file where ~/w/.trash should be makes every copy fail.
	if err := os.WriteFile(filepath.Join(w, trashDirName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wt := removalFixture(t, "probe", true)
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	removeWorktree = func(wt worktree) error {
		t.Errorf("removed %s despite a failed backup", wt)
		return nil
	}
	withYes(t)
	paths := []func() error{
		func() error { return processRm(inventoryItem{Worktree: &wt, PRIndex: -1}) },
		func() error { return cleanRemove(wt) },
		func() error { return closeMergedItem(inventoryItem{Worktree: &wt, PRIndex: -1}) },
		func() error { return closeMergedWorktree(wt, "merged") },
	}
	for i, run := range paths {
		if err := run(); err == nil {
			t.Errorf("path %d succeeded despite a failed backup", i)
		}
	}
	if stubExists() {
		t.Errorf("stub made despite a failed backup")
	}
}

func TestBackupCopiesPlanMD(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	for _, withWork := range []bool{true, false} {
		branch := "notes-only"
		if withWork {
			branch = "with-work"
		}
		dir := filepath.Join(w, "cloud", branch)
		if withWork {
			writeMeta(t, dir, plan{Title: branch, Status: statusOpen})
		} else if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		notes := []byte("# notes\nkeep me\n")
		if err := os.WriteFile(filepath.Join(dir, "plan.md"), notes, 0o644); err != nil {
			t.Fatal(err)
		}
		trash, err := backupToTrash(worktree{Path: dir, Repo: "cloud", Branch: branch})
		want := filepath.Join(w, trashDirName, "cloud", branch+"-"+stamp)
		if err != nil || trash != want {
			t.Fatalf("%s: backupToTrash = %q, %v; want %q", branch, trash, err, want)
		}
		if got, err := os.ReadFile(filepath.Join(want, "plan.md")); err != nil || !bytes.Equal(got, notes) {
			t.Errorf("%s: plan.md not copied byte-identical: %v", branch, err)
		}
	}
}
