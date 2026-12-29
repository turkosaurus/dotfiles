package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

// fixedTrashTime pins the .trash timestamp for the test.
func fixedTrashTime(t *testing.T) string {
	t.Helper()
	saved := trashNow
	t.Cleanup(func() { trashNow = saved })
	trashNow = func() time.Time { return time.Date(2026, 12, 22, 9, 30, 5, 0, time.UTC) }
	return "20261222-093005"
}

func TestPreservePendingToTrash(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	dir := filepath.Join(w, "cloud", "chore")
	plantest.WriteMeta(t, dir, plan.Plan{Title: "t", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: "https://github.com/o/r/issues/1"}},
		PRs: []plan.PR{{URL: "https://github.com/o/r/pull/2", Comments: []plan.Comment{
			{Title: "a", Status: plan.StatusOpen, Thread: "T1", Comment: "fix a"},
			{Title: "b", Status: plan.StatusClosed, Thread: "T2", Comment: "fix b"},
		}}}})
	before, err := os.ReadFile(plan.MetaPath(dir))
	require.NoError(t, err)
	job := filepath.Join(dir, plan.DirName, "deploy.sh")
	require.NoError(t, os.WriteFile(job, []byte("#!/usr/bin/env bash\n"), 0o755))
	wt := worktree{Path: dir, Repo: "cloud", Branch: "turk/chore"}
	got, err := preservePending(wt)
	require.NoError(t, err, "preservePending")
	want := filepath.Join(w, trashDirName, "cloud", "turk-chore-"+stamp)
	assert.Equal(t, want, got.dir, "preservePending trash dir")
	for _, name := range []string{plan.MetaFile, plan.ReviewFile, "deploy.sh"} {
		src, _ := os.ReadFile(filepath.Join(dir, plan.DirName, name))
		dst, err := os.ReadFile(filepath.Join(want, plan.DirName, name))
		if assert.NoError(t, err, "%s not copied", name) {
			assert.Equal(t, string(src), string(dst), "%s not copied", name)
		}
	}
	fi, err := os.Stat(filepath.Join(want, plan.DirName, "deploy.sh"))
	if assert.NoError(t, err, "job mode not kept") {
		assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm(), "job mode not kept")
	}
	// The copy is restorable: it reads back as the same plan.
	back, err := plan.Read(plan.MetaPath(want))
	if assert.NoError(t, err, "trash copy unreadable") {
		assert.Len(t, back.PRs[0].Comments, 2, "trash copy comments")
	}
	// Trash never shows up as a worktree or stub.
	wts, err := listWorktrees()
	require.NoError(t, err)
	for _, x := range wts {
		assert.NotContains(t, x.Path, trashDirName, "trash listed")
	}
	// Removal only backs up: the plan is unchanged and no stub is made
	// for its issue.
	after, _ := os.ReadFile(plan.MetaPath(dir))
	assert.Equal(t, string(before), string(after), "worktree plan changed")
	assert.NoDirExists(t, filepath.Join(w, "r", "1"), "stub created on removal")
}

func TestPreservePendingEmptyPlan(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	dir := filepath.Join(w, "cloud", "idle")
	plantest.WriteMeta(t, dir, plan.Plan{Title: "idle", Status: plan.StatusOpen})
	trash, err := preservePending(worktree{Path: dir, Repo: "cloud", Branch: "idle"})
	require.NoError(t, err, "preservePending")
	assert.Equal(t, filepath.Join(w, trashDirName, "cloud", "idle-"+stamp), trash.dir,
		"want backup")
}

func TestPreservePendingNothingToCopy(t *testing.T) {
	w := tempWorkDir(t)
	dir := filepath.Join(w, "cloud", "bare")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	trash, err := preservePending(worktree{Path: dir, Repo: "cloud", Branch: "bare"})
	if assert.NoError(t, err, "preservePending") {
		assert.Empty(t, trash.dir, "want nothing")
	}
	assert.NoFileExists(t, filepath.Join(w, trashDirName), "trash created with nothing to copy")
	assert.NoDirExists(t, filepath.Join(w, trashDirName), "trash created with nothing to copy")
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
		assert.FileExists(t, filepath.Join(trash, plan.DirName, want),
			"%s removed before its trash copy existed", wt)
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
	p := plan.Plan{Title: branch, Status: plan.StatusWorking}
	if issue {
		p.Issues = []plan.Issue{{URL: "https://github.com/o/lab/issues/7", Title: "lab issue"}}
	}
	plantest.WriteMeta(t, dir, p)
	require.NoError(t, os.WriteFile(filepath.Join(dir, plan.DirName, "job.sh"),
		[]byte("#!/usr/bin/env bash\n"), 0o755))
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

// removalPaths are every way work removes a worktree.
var removalPaths = map[string]func(worktree) error{
	"rm": func(wt worktree) error {
		return processRm(inventoryItem{Worktree: &wt, PRIndex: -1})
	},
	"clean": cleanRemove,
	"merge": func(wt worktree) error {
		return closeMergedItem(inventoryItem{Worktree: &wt, PRIndex: -1})
	},
	"auto-close": func(wt worktree) error {
		return closeMergedWorktree(wt, "merged")
	},
}

func TestRemovalBacksUp(t *testing.T) {
	for name, remove := range removalPaths {
		t.Run(name, func(t *testing.T) {
			tempWorkDir(t)
			stamp := fixedTrashTime(t)
			wt := removalFixture(t, "probe", true)
			removed := fakeRemove(t, stamp, "job.sh")
			require.NoError(t, remove(wt))
			assert.Len(t, *removed, 1, "removed")
			assert.False(t, stubExists(), "stub made on removal")
		})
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
	require.Error(t, runRm(&rmCmd{Name: "cloud/probe"}), "declined rm")
	assert.Empty(t, *removed, "declined rm removed")
	answer = true
	require.NoError(t, runRm(&rmCmd{Name: "cloud/probe"}), "confirmed rm")
	assert.Len(t, *removed, 1, "confirmed rm removed")
	if assert.Len(t, asked, 2, "asked") {
		assert.Equal(t, wt.Path, asked[0], "asked")
	}
}

func TestBrokenPlanBackedUp(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "broken", false)
	require.NoError(t, os.WriteFile(plan.MetaPath(wt.Path), []byte("title = [\n"), 0o644))
	removed := fakeRemove(t, stamp, plan.MetaFile)
	require.NoError(t, processRm(inventoryItem{Worktree: &wt, PRIndex: -1}), "processRm")
	assert.Len(t, *removed, 1, "removed")
	trash := filepath.Join(defaultWorkDir, trashDirName, "cloud", "broken-"+stamp)
	got, err := os.ReadFile(plan.MetaPath(trash))
	if assert.NoError(t, err, "broken plan not copied") {
		assert.Equal(t, "title = [\n", string(got), "broken plan not copied byte-identical")
	}
}

func TestBackupFailureAbortsRemoval(t *testing.T) {
	w := tempWorkDir(t)
	fixedTrashTime(t)
	// A file where ~/w/.trash should be makes every copy fail.
	require.NoError(t, os.WriteFile(filepath.Join(w, trashDirName), nil, 0o644))
	wt := removalFixture(t, "probe", true)
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	removeWorktree = func(wt worktree) error {
		assert.Failf(t, "removed despite a failed backup", "%s", wt)
		return nil
	}
	withYes(t)
	for name, remove := range removalPaths {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, remove(wt), "succeeded despite a failed backup")
		})
	}
	assert.False(t, stubExists(), "stub made despite a failed backup")
}

func TestBackupCopiesPlanMD(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	for _, withWork := range []bool{true, false} {
		branch := "notes-only"
		if withWork {
			branch = "with-work"
		}
		t.Run(branch, func(t *testing.T) {
			dir := filepath.Join(w, "cloud", branch)
			if withWork {
				plantest.WriteMeta(t, dir, plan.Plan{Title: branch, Status: plan.StatusOpen})
			} else {
				require.NoError(t, os.MkdirAll(dir, 0o755))
			}
			notes := []byte("# notes\nkeep me\n")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "plan.md"), notes, 0o644))
			trash, err := backupToTrash(worktree{Path: dir, Repo: "cloud", Branch: branch})
			want := filepath.Join(w, trashDirName, "cloud", branch+"-"+stamp)
			require.NoError(t, err, "backupToTrash")
			require.Equal(t, want, trash.dir, "backupToTrash")
			got, err := os.ReadFile(filepath.Join(want, "plan.md"))
			if assert.NoError(t, err, "plan.md not copied") {
				assert.Equal(t, string(notes), string(got), "plan.md not copied byte-identical")
			}
		})
	}
}

func TestBackupToTrashSameSecond(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "probe", false)
	first, err := backupToTrash(wt)
	require.NoError(t, err, "first backup")
	second, err := backupToTrash(wt)
	require.NoError(t, err, "second backup")
	base := filepath.Join(defaultWorkDir, trashDirName, "cloud", "probe-"+stamp)
	assert.Equal(t, base, first.dir, "first backup dir")
	assert.Equal(t, base+"-2", second.dir, "second backup dir")
	for _, d := range []string{first.dir, second.dir} {
		assert.FileExists(t, plan.MetaPath(d), "%s: no copy", d)
	}
}

func TestBackupToTrashSkipsLegacyLinks(t *testing.T) {
	w := tempWorkDir(t)
	stamp := fixedTrashTime(t)
	secret := filepath.Join(t.TempDir(), "id_ed25519")
	require.NoError(t, os.WriteFile(secret, []byte("private\n"), 0o600))
	dir := filepath.Join(w, "cloud", "linked")
	plantest.WriteMeta(t, dir, plan.Plan{Title: "linked", Status: plan.StatusOpen})
	toml := filepath.Join(dir, plan.LegacyFile)
	notes := filepath.Join(dir, planNotesFileName)
	require.NoError(t, os.Symlink(secret, toml))
	require.NoError(t, os.Mkdir(notes, 0o755))

	trash, err := backupToTrash(worktree{Path: dir, Repo: "cloud", Branch: "linked"})
	require.NoError(t, err, "backupToTrash")
	want := filepath.Join(w, trashDirName, "cloud", "linked-"+stamp)
	assert.Equal(t, want, trash.dir, "trash dir")
	assert.Equal(t, []string{toml, notes}, trash.skipped, "skipped")
	assert.FileExists(t, plan.MetaPath(want), ".work not copied")
	for _, name := range []string{plan.LegacyFile, planNotesFileName} {
		_, err := os.Lstat(filepath.Join(want, name))
		assert.ErrorIs(t, err, os.ErrNotExist, "%s copied", name)
	}
}

func TestCopyFileRefusesLinks(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	require.NoError(t, os.WriteFile(secret, []byte("private\n"), 0o600))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(secret, link))
	dst := filepath.Join(dir, "copy")
	assert.Error(t, copyFile(link, dst), "copied through a symlink")
	assert.Error(t, copyFile(dir, dst), "copied a directory")
	assert.NoFileExists(t, dst)
	require.NoError(t, copyFile(secret, dst), "regular file")
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "private\n", string(got))
}

func TestBackupToTrashUnreadable(t *testing.T) {
	w := tempWorkDir(t)
	dir := filepath.Join(w, "cloud", "locked")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o000))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	_, err := backupToTrash(worktree{Path: dir, Repo: "cloud", Branch: "locked"})
	assert.Error(t, err, "unreadable dir backed up as empty")
}
