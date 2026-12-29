package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// tempWorkDir points defaultWorkDir and plan.WorkDir at a fresh temp
// dir for the test and restores them afterwards.
func tempWorkDir(t *testing.T) string {
	t.Helper()
	dir := plantest.WorkDir(t)
	plantest.Swap(t, &defaultWorkDir, dir)
	t.Setenv(nextEnv, filepath.Join(t.TempDir(), "next"))
	return dir
}

func TestNewIssueStub(t *testing.T) {
	w := tempWorkDir(t)
	saved := fetchIssue
	t.Cleanup(func() { fetchIssue = saved })
	calls := 0
	fetchIssue = func(url string) (plan.Issue, error) {
		calls++
		return plan.Issue{URL: url, Title: "fetched\x1b]0;x\x07"}, nil
	}
	url := "https://github.com/getlantern/lab/issues/7"
	made, err := newIssueStub(url)
	require.NoError(t, err, "newIssueStub")
	require.Equal(t, filepath.Join(w, "lab", "7"), made.dir)
	assert.True(t, made.created, "created")
	assert.Equal(t, "lab:7", made.label)
	assert.Equal(t, `fetched\x{1b}]0;x\x{07}`, made.title, "title not escaped")
	p, err := plan.Read(plan.MetaPath(made.dir))
	if assert.NoError(t, err) {
		assert.Equal(t, "fetched\x1b]0;x\x07", p.Title)
		assert.Equal(t, plan.StatusOpen, p.Status)
	}
	// An existing stub is reused without fetching.
	made, err = newIssueStub(url)
	require.NoError(t, err, "second newIssueStub")
	assert.False(t, made.created, "second newIssueStub created")
	assert.Equal(t, 1, calls, "fetches")
}

func TestListWorktreesStubs(t *testing.T) {
	w := tempWorkDir(t)
	mkdir := func(parts ...string) string {
		d := filepath.Join(append([]string{w}, parts...)...)
		require.NoError(t, os.MkdirAll(d, 0o755))
		return d
	}
	wt := mkdir("repo", "feature")
	out, err := exec.Command("git", "init", "-q", wt).CombinedOutput()
	require.NoError(t, err, "git init: %s", out)
	iss := plan.Issue{URL: "https://github.com/o/repo/issues/4400"}
	_, err = plan.NewStub(iss, plan.StatusOpen, time.Time{})
	require.NoError(t, err, "NewStub")
	mkdir("repo", "old-branch", ".claude")
	wrong := mkdir("repo", "99")
	p := plan.New("wrong")
	p.Issues = []plan.Issue{{URL: "https://github.com/o/repo/issues/98"}}
	p.Path = plan.MetaPath(wrong)
	require.NoError(t, plan.Write(p))
	mkdir(".trash", "repo", "x")
	mkdir("repo", ".hidden")

	wts, err := listWorktrees()
	require.NoError(t, err, "listWorktrees")
	seen := map[string]bool{}
	for _, x := range wts {
		rel, _ := filepath.Rel(w, x.Path)
		seen[rel] = x.Stub
	}
	want := map[string]bool{
		"repo/feature":    false,
		"repo/4400":       true,
		"repo/old-branch": false,
		"repo/99":         false,
	}
	assert.Equal(t, want, seen, "listWorktrees rel path -> stub")
}

func TestNewIssueStubRejectsNonStubDir(t *testing.T) {
	w := tempWorkDir(t)
	saved := fetchIssue
	t.Cleanup(func() { fetchIssue = saved })
	fetchIssue = func(url string) (plan.Issue, error) {
		assert.Fail(t, "fetched for an existing dir")
		return plan.Issue{URL: url}, nil
	}
	dir := filepath.Join(w, "lab", "7")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".claude"), 0o755))
	_, err := newIssueStub("https://github.com/o/lab/issues/7")
	require.ErrorContains(t, err, dir, "want error naming the dir")
	assert.NoFileExists(t, plan.MetaPath(dir), "meta written into non-stub dir")
}

func TestIsStubInsideGitRepo(t *testing.T) {
	outer := t.TempDir()
	out, err := exec.Command("git", "init", "-q", outer).CombinedOutput()
	require.NoError(t, err, "git init: %s", out)
	saved := defaultWorkDir
	t.Cleanup(func() { setWorkDir(saved) })
	setWorkDir(filepath.Join(outer, "w"))

	p, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	dir := filepath.Dir(filepath.Dir(p.Path))
	assert.True(t, plan.IsStub(dir), "stub nested in a git repo not detected")
	assert.False(t, isGitCheckout(dir), "isGitCheckout(stub)")
	assert.True(t, isGitCheckout(outer), "isGitCheckout(repo)")
	wts, err := listWorktrees()
	require.NoError(t, err, "listWorktrees")
	if assert.Len(t, wts, 1, "want one stub") {
		assert.True(t, wts[0].Stub, "listWorktrees = %+v; want one stub", wts)
	}
}

func TestStubForCwd(t *testing.T) {
	w := tempWorkDir(t)
	stub, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/eng/issues/12"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	dir := filepath.Dir(filepath.Dir(stub.Path))
	for _, cwd := range []string{dir, filepath.Join(dir, plan.DirName)} {
		got, ok := stubForCwd(cwd)
		assert.True(t, ok, "stubForCwd(%s) found no stub", cwd)
		assert.Equal(t, dir, got, "stubForCwd(%s)", cwd)
	}
	other := filepath.Join(w, "eng", "branch")
	plantest.WriteMeta(t, other, plan.Plan{Title: "b", Status: plan.StatusOpen})
	for _, cwd := range []string{other, w, t.TempDir()} {
		_, ok := stubForCwd(cwd)
		assert.False(t, ok, "stubForCwd(%s) reported a stub", cwd)
	}
}

// stubFixture creates stub eng/12 and returns its dir.
func stubFixture(t *testing.T, slug, repo string) string {
	t.Helper()
	p, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/eng/issues/12", Title: "probe it"},
		plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	p.Slug, p.Repo = slug, repo
	require.NoError(t, plan.Write(p))
	return filepath.Dir(filepath.Dir(p.Path))
}

func TestLinkStub(t *testing.T) {
	w := tempWorkDir(t)
	stub := stubFixture(t, "", "")
	wt := filepath.Join(w, "cloud", "jay-probe")
	require.NoError(t, os.MkdirAll(wt, 0o755))
	require.NoError(t, seedPlan(wt, "jay-probe"))
	for range 2 {
		require.NoError(t, linkStub(stub, wt, "cloud", "probe"), "linkStub")
	}
	wp, err := plan.Read(plan.PathFor(wt))
	require.NoError(t, err)
	want := []plan.Issue{{URL: "https://github.com/o/eng/issues/12", Title: "probe it"}}
	assert.Equal(t, want, wp.Issues, "worktree issues")
	sp, err := plan.Read(plan.PathFor(stub))
	require.NoError(t, err)
	assert.Equal(t, "cloud", sp.Repo, "stub repo")
	assert.Equal(t, "probe", sp.Slug, "stub slug")
}

// fakeBranchWorktree records branchWorktree calls and seeds the worktree.
// It also fakes gitRun, accepting any branch name without "..".
func fakeBranchWorktree(t *testing.T, calls *[]string) {
	t.Helper()
	saved, savedGit, savedBranch := branchWorktree, gitRun, checkoutBranch
	t.Cleanup(func() { branchWorktree, gitRun, checkoutBranch = saved, savedGit, savedBranch })
	// Fixture branches have no slash, so the dir name is the branch.
	checkoutBranch = func(dir string) (string, error) { return filepath.Base(dir), nil }
	gitRun = func(dir string, args ...string) error {
		if args[0] == "check-ref-format" && strings.Contains(args[len(args)-1], "..") {
			return errors.New("not a valid branch name")
		}
		return nil
	}
	branchWorktree = func(repo, branch string) error {
		*calls = append(*calls, repo+" "+branch)
		dir := filepath.Join(defaultWorkDir, repo, branchSlug(branch))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return seedPlan(dir, branch)
	}
}

func TestNewFromStub(t *testing.T) {
	for _, tc := range []struct {
		name, stubRepo, repo, prefix, want string
	}{
		{"stub repo", "cloud", "", "jay-", "cloud jay-probe"},
		{"repo flag wins", "cloud", "lab", "", "lab probe"},
		{"picked repo", "", "", "", "picked probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := tempWorkDir(t)
			stub := stubFixture(t, "probe", tc.stubRepo)
			var calls []string
			fakeBranchWorktree(t, &calls)
			saved := pickRepo
			t.Cleanup(func() { pickRepo = saved })
			pickRepo = func() (string, error) { return "picked", nil }

			require.NoError(t, newFromStub(stub, tc.repo, tc.prefix), "newFromStub")
			require.Equal(t, []string{tc.want}, calls)
			repo, branch, _ := strings.Cut(tc.want, " ")
			wp, err := plan.Read(plan.PathFor(filepath.Join(w, repo, branch)))
			if assert.NoError(t, err, "worktree plan") {
				assert.Len(t, wp.Issues, 1, "worktree plan issues")
			}
			sp, _ := plan.Read(plan.PathFor(stub))
			assert.Equal(t, repo, sp.Repo, "stub repo")
		})
	}
}

func TestNewFromStubRefuses(t *testing.T) {
	for _, tc := range []struct {
		name, slug, prefix, want string
	}{
		{"no slug", "", "", "work meta put"},
		{"bad slug", "a..b", "jay-", "jay-a..b"},
		{"numeric", "4400", "", "branch 4400 would collide with issue stub cloud/4400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			stub := stubFixture(t, tc.slug, "cloud")
			var calls []string
			fakeBranchWorktree(t, &calls)
			saved := promptSlug
			t.Cleanup(func() { promptSlug = saved })
			promptSlug = func() (string, error) { return "", tty.ErrNoTerminal }

			err := newFromStub(stub, "", tc.prefix)
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, calls, "branched")
		})
	}
}

// nextPath returns what emitPath last wrote to $WORK_NEXT, or "" when
// nothing was.
func nextPath(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(nextEnv))
	if os.IsNotExist(err) {
		return ""
	}
	require.NoError(t, err)
	return strings.TrimSpace(string(data))
}

func TestNewFromStubLinkFailureEmitsNothing(t *testing.T) {
	w := tempWorkDir(t)
	stub := stubFixture(t, "probe", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	wt := filepath.Join(w, "cloud", "probe")
	// The branch is made, but its plan cannot be read: linkStub fails.
	branchWorktree = func(repo, branch string) error {
		calls = append(calls, repo+" "+branch)
		if err := os.MkdirAll(filepath.Join(wt, plan.DirName), 0o755); err != nil {
			return err
		}
		return os.WriteFile(plan.MetaPath(wt), []byte("title = [\n"), 0o644)
	}
	require.Error(t, newFromStub(stub, "", ""),
		"newFromStub succeeded despite a broken worktree plan")
	assert.Empty(t, nextPath(t), "emitted a path after a failed link")

	// Rerun once the checkout exists and its plan is fixed: no second
	// branch, the link completes, and only then the path is emitted.
	require.NoError(t, os.Mkdir(filepath.Join(wt, ".git"), 0o755))
	require.NoError(t, os.WriteFile(plan.MetaPath(wt),
		[]byte("title = 'probe'\nstatus = 'open'\n"), 0o644))
	require.NoError(t, newFromStub(stub, "", ""), "rerun")
	assert.Len(t, calls, 1, "branchWorktree calls")
	wp, err := plan.Read(plan.MetaPath(wt))
	if assert.NoError(t, err, "worktree plan") {
		assert.Len(t, wp.Issues, 1, "worktree plan issues")
	}
	assert.Equal(t, wt, nextPath(t), "emitted path")
}

func TestNewFromStubRerunWrongBranch(t *testing.T) {
	w := tempWorkDir(t)
	stub := stubFixture(t, "probe", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	wt := filepath.Join(w, "cloud", "probe")
	require.NoError(t, os.MkdirAll(filepath.Join(wt, ".git"), 0o755))
	require.NoError(t, seedPlan(wt, "probe"))
	before, err := os.ReadFile(plan.MetaPath(wt))
	require.NoError(t, err)
	checkoutBranch = func(string) (string, error) { return "someone-else", nil }

	err = newFromStub(stub, "", "")
	// The refusal names both branches.
	require.ErrorContains(t, err, "someone-else")
	require.ErrorContains(t, err, `"probe"`)
	after, _ := os.ReadFile(plan.MetaPath(wt))
	assert.Equal(t, before, after, "linked into someone else's worktree")
	assert.Empty(t, calls, "branchWorktree calls")
	assert.Empty(t, nextPath(t), "emitted path")
}

func TestNewFromStubBadRepo(t *testing.T) {
	for _, tc := range []struct{ name, stubRepo, repo string }{
		{"hand-edited stub repo", "..", ""},
		{"stub repo path", "a/b", ""},
		{"repo flag", "", "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			stub := stubFixture(t, "probe", tc.stubRepo)
			var calls []string
			fakeBranchWorktree(t, &calls)
			err := newFromStub(stub, tc.repo, "")
			assert.ErrorContains(t, err, "invalid repo")
			assert.Empty(t, calls, "branched")
		})
	}
}

func TestBranchOffMainBadRepo(t *testing.T) {
	w := tempWorkDir(t)
	saved := reposDir
	t.Cleanup(func() { reposDir = saved })
	repos := filepath.Join(t.TempDir(), "repos")
	require.NoError(t, os.MkdirAll(repos, 0o755))
	reposDir = func() string { return repos }
	for _, repo := range []string{"..", ".", "a/../.."} {
		_, err := branchOffMainDir(repo, "feat")
		assert.ErrorContains(t, err, "invalid repo", "repo %q", repo)
	}
	entries, err := os.ReadDir(w)
	require.NoError(t, err)
	assert.Empty(t, entries, "work dir changed")
}

func TestNewIssueStubFetch(t *testing.T) {
	w := tempWorkDir(t)
	url := "https://github.com/o/lab/issues/7"
	failed := errors.New("rate limited")
	plantest.Swap(t, &fetchIssue, func(string) (plan.Issue, error) { return plan.Issue{}, failed })
	_, err := newIssueStub(url)
	assert.ErrorIs(t, err, failed)
	assert.NoDirExists(t, filepath.Join(w, "lab", "7"))

	// GitHub may leave the URL out; the stub keeps the one asked for.
	fetchIssue = func(string) (plan.Issue, error) { return plan.Issue{Title: "t"}, nil }
	require.NoError(t, runNew(&newCmd{Arg: url}))
	p, err := plan.Read(plan.MetaPath(filepath.Join(w, "lab", "7")))
	require.NoError(t, err)
	if assert.Len(t, p.Issues, 1) {
		assert.Equal(t, url, p.Issues[0].URL)
	}
	assert.Equal(t, filepath.Join(w, "lab", "7"), nextPath(t), "emitted path")
}
