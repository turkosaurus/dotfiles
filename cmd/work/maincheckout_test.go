package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// git runs git in dir and returns its trimmed output.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// mainFixture makes a repo with one commit on main at <tmp>/<repo>, outside
// the work dir w, and adds a worktree for each branch under w/<repo>.
func mainFixture(t *testing.T, w, repo string, branches ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), repo)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	for _, b := range branches {
		git(t, dir, "worktree", "add", "-q", "-b", b, filepath.Join(w, repo, b))
	}
	return dir
}

// mains returns the main checkouts in wts.
func mains(wts []worktree) []worktree {
	var out []worktree
	for _, wt := range wts {
		if wt.Main {
			out = append(out, wt)
		}
	}
	return out
}

func TestListWorktreesFindsMainCheckout(t *testing.T) {
	w := tempWorkDir(t)
	dir := mainFixture(t, w, "dotfiles", "a", "b")
	git(t, dir, "switch", "-q", "-c", "topic")

	wts, err := listWorktrees()
	require.NoError(t, err, "listWorktrees")
	assert.Len(t, wts, 3, "two worktrees and one main checkout")
	got := mains(wts)
	require.Len(t, got, 1, "main checkout listed once per repo")
	assert.Equal(t, dir, got[0].Path, "main checkout path")
	assert.Equal(t, "dotfiles", got[0].Repo, "main checkout repo")
	assert.Equal(t, "topic", got[0].Branch, "main checkout branch")
}

func TestListWorktreesSkipsMainInsideWorkDir(t *testing.T) {
	w := tempWorkDir(t)
	dir := filepath.Join(w, "cloud", "main")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, dir, "worktree", "add", "-q", "-b", "feat", filepath.Join(w, "cloud", "feat"))

	wts, err := listWorktrees()
	require.NoError(t, err, "listWorktrees")
	assert.Empty(t, mains(wts), "main checkout under ~/w is already listed")
	assert.Len(t, wts, 2, "listWorktrees")
}

func TestInventoryHidesIdleMainCheckout(t *testing.T) {
	w := tempWorkDir(t)
	dir := mainFixture(t, w, "dotfiles", "a")

	items, err := loadInventory(true, false)
	require.NoError(t, err, "loadInventory")
	assert.Len(t, items, 1, "main checkout on main is hidden")

	git(t, dir, "switch", "-q", "-c", "topic")
	items, err = loadInventory(true, false)
	require.NoError(t, err, "loadInventory")
	require.Len(t, items, 2, "main checkout off main is shown")
	var icons []string
	for _, it := range items {
		icons = append(icons, it.row()[0])
	}
	assert.Contains(t, icons, iconMain, "main checkout row icon")
}

func TestRmRefusesMainCheckout(t *testing.T) {
	removed := false
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	removeWorktree = func(worktree) error { removed = true; return nil }

	wt := worktree{Path: t.TempDir(), Repo: "dotfiles", Branch: "topic", Main: true}
	err := processRm(inventoryItem{Worktree: &wt})
	assert.ErrorContains(t, err, "main checkout", "processRm")
	assert.False(t, removed, "main checkout removed")
}

// mergedFixture clones a bare origin, then merges branch topic into
// origin's main from a second clone, so the first clone sits on a
// finished branch.
func mergedFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	git(t, root, "init", "-q", "--bare", "-b", "main", origin)
	seed := filepath.Join(root, "seed")
	git(t, root, "clone", "-q", origin, seed)
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, seed, "push", "-q", "origin", "main")

	dir := filepath.Join(root, "dotfiles")
	git(t, root, "clone", "-q", origin, dir)
	git(t, dir, "switch", "-q", "-c", "topic")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "topic")
	git(t, dir, "push", "-q", "origin", "topic")

	git(t, seed, "fetch", "-q", "origin")
	git(t, seed, "merge", "-q", "--no-ff", "-m", "merge", "origin/topic")
	git(t, seed, "push", "-q", "origin", "main")
	return dir
}

func TestFinishMainSwitchesAndDeletes(t *testing.T) {
	dir := mergedFixture(t)
	wt := worktree{Path: dir, Repo: "dotfiles", Branch: "topic", Main: true}
	require.NoError(t, gitFinishMain(wt), "gitFinishMain")
	assert.Equal(t, "main", git(t, dir, "branch", "--show-current"), "checked out")
	assert.Empty(t, git(t, dir, "branch", "--list", "topic"), "topic kept")
	assert.Equal(t, git(t, dir, "rev-parse", "origin/main"),
		git(t, dir, "rev-parse", "HEAD"), "main not fast-forwarded")
}

func TestFinishMainKeepsUnmergedBranch(t *testing.T) {
	dir := mergedFixture(t)
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "unpushed")
	wt := worktree{Path: dir, Repo: "dotfiles", Branch: "topic", Main: true}
	assert.ErrorContains(t, gitFinishMain(wt), "branch -d", "gitFinishMain")
	assert.NotEmpty(t, git(t, dir, "branch", "--list", "topic"), "unmerged topic deleted")
}

func TestRepoCloneFallsBackToMainCheckout(t *testing.T) {
	w := tempWorkDir(t)
	dir := mainFixture(t, w, "dotfiles", "a")
	saved := reposDir
	t.Cleanup(func() { reposDir = saved })
	repos := t.TempDir()
	reposDir = func() string { return repos }

	got, err := repoClone("dotfiles")
	require.NoError(t, err, "repoClone")
	assert.Equal(t, dir, got, "repoClone")

	_, err = repoClone("missing")
	assert.ErrorContains(t, err, `repo "missing" not found`, "repoClone")

	clone := filepath.Join(repos, "dotfiles")
	require.NoError(t, os.MkdirAll(clone, 0o755))
	got, err = repoClone("dotfiles")
	require.NoError(t, err, "repoClone")
	assert.Equal(t, clone, got, "clone under repos dir wins")
}
