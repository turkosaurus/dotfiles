package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func TestStubBranch(t *testing.T) {
	if got := stubBranch("jay-", "probe"); got != "jay-probe" {
		t.Errorf("stubBranch = %q", got)
	}
	if got := stubBranch("", "probe"); got != "probe" {
		t.Errorf("stubBranch no prefix = %q", got)
	}
}

func TestConfigBranchPrefix(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	cfg := filepath.Join(tmp, "config.toml")
	t.Setenv("WORK_CONFIG", cfg)
	if err := os.WriteFile(cfg, []byte("[path]\nbranch_prefix = 'jay-'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := loadConfig()
	if err != nil || c.Path.BranchPrefix != "jay-" {
		t.Errorf("loadConfig = %+v, %v", c.Path, err)
	}
	var tmpl config
	if err := toml.Unmarshal([]byte(defaultConfigTemplate), &tmpl); err != nil {
		t.Fatalf("template: %v", err)
	}
	if !strings.Contains(defaultConfigTemplate, "branch_prefix") {
		t.Errorf("template lacks branch_prefix")
	}
}

func TestStubForCwd(t *testing.T) {
	w := tempWorkDir(t)
	stub, err := newStub(Issue{URL: "https://github.com/o/eng/issues/12"}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(filepath.Dir(stub.Path))
	for _, cwd := range []string{dir, filepath.Join(dir, workDirName)} {
		if got, ok := stubForCwd(cwd); !ok || got != dir {
			t.Errorf("stubForCwd(%s) = %q, %v", cwd, got, ok)
		}
	}
	other := filepath.Join(w, "eng", "branch")
	writeMeta(t, other, plan{Title: "b", Status: statusOpen})
	for _, cwd := range []string{other, w, t.TempDir()} {
		if _, ok := stubForCwd(cwd); ok {
			t.Errorf("stubForCwd(%s) reported a stub", cwd)
		}
	}
}

// stubFixture creates stub eng/12 and returns its dir.
func stubFixture(t *testing.T, slug, repo string) string {
	t.Helper()
	p, err := newStub(Issue{URL: "https://github.com/o/eng/issues/12", Title: "probe it"},
		statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	p.Slug, p.Repo = slug, repo
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(p.Path))
}

func TestLinkStub(t *testing.T) {
	w := tempWorkDir(t)
	stub := stubFixture(t, "", "")
	wt := filepath.Join(w, "cloud", "jay-probe")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := seedPlan(wt, "jay-probe"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := linkStub(stub, wt, "cloud", "probe"); err != nil {
			t.Fatalf("linkStub: %v", err)
		}
	}
	wp, err := readPlan(planPathFor(wt))
	if err != nil {
		t.Fatal(err)
	}
	want := []Issue{{URL: "https://github.com/o/eng/issues/12", Title: "probe it"}}
	if !reflect.DeepEqual(wp.Issues, want) {
		t.Errorf("worktree issues = %+v", wp.Issues)
	}
	sp, err := readPlan(planPathFor(stub))
	if err != nil {
		t.Fatal(err)
	}
	if sp.Repo != "cloud" || sp.Slug != "probe" {
		t.Errorf("stub repo/slug = %q/%q", sp.Repo, sp.Slug)
	}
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
	w := tempWorkDir(t)
	stub := stubFixture(t, "probe", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)

	if err := newFromStub(stub, "", "jay-"); err != nil {
		t.Fatalf("newFromStub: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"cloud jay-probe"}) {
		t.Errorf("calls = %v", calls)
	}
	wp, err := readPlan(planPathFor(filepath.Join(w, "cloud", "jay-probe")))
	if err != nil || len(wp.Issues) != 1 {
		t.Errorf("worktree plan = %+v, %v", wp, err)
	}
}

func TestNewFromStubRepoFlagWins(t *testing.T) {
	tempWorkDir(t)
	stub := stubFixture(t, "probe", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	if err := newFromStub(stub, "lab", ""); err != nil {
		t.Fatalf("newFromStub: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"lab probe"}) {
		t.Errorf("calls = %v", calls)
	}
	sp, _ := readPlan(planPathFor(stub))
	if sp.Repo != "lab" {
		t.Errorf("stub repo = %q, want lab", sp.Repo)
	}
}

func TestNewFromStubNeedsSlug(t *testing.T) {
	tempWorkDir(t)
	stub := stubFixture(t, "", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	saved := promptSlug
	t.Cleanup(func() { promptSlug = saved })
	promptSlug = func() (string, error) { return "", errNoTerminal }

	err := newFromStub(stub, "", "")
	if err == nil || !strings.Contains(err.Error(), "work meta put") {
		t.Errorf("err = %v, want slug hint", err)
	}
	if len(calls) != 0 {
		t.Errorf("branched without a slug: %v", calls)
	}
}

func TestNewFromStubPicksRepo(t *testing.T) {
	tempWorkDir(t)
	stub := stubFixture(t, "probe", "")
	var calls []string
	fakeBranchWorktree(t, &calls)
	saved := pickRepo
	t.Cleanup(func() { pickRepo = saved })
	pickRepo = func() (string, error) { return "picked", nil }
	if err := newFromStub(stub, "", ""); err != nil {
		t.Fatalf("newFromStub: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"picked probe"}) {
		t.Errorf("calls = %v", calls)
	}
}

// fakePR swaps ghPRView, gitRun, and reposDir for the PR flow.
func fakePR(t *testing.T, head prHead) (*[]string, string) {
	t.Helper()
	savedView, savedGit, savedRepos := ghPRView, gitRun, reposDir
	t.Cleanup(func() { ghPRView, gitRun, reposDir = savedView, savedGit, savedRepos })
	repos := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repos, "cloud"), 0o755); err != nil {
		t.Fatal(err)
	}
	var calls []string
	ghPRView = func(string) (prHead, error) { return head, nil }
	gitRun = func(dir string, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "rev-parse" {
			return errors.New("no local branch")
		}
		if args[0] == "worktree" {
			return os.MkdirAll(args[len(args)-2], 0o755)
		}
		return nil
	}
	reposDir = func() string { return repos }
	return &calls, repos
}

func TestNewFromPR(t *testing.T) {
	w := tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "turk/probe", Title: "Add probe"})
	url := "https://github.com/o/cloud/pull/4418"
	if err := newFromPR(url); err != nil {
		t.Fatalf("newFromPR: %v", err)
	}
	wt := filepath.Join(w, "cloud", "turk-probe")
	want := []string{
		"fetch origin -- +refs/heads/turk/probe:refs/remotes/origin/turk/probe",
		"rev-parse --verify --quiet refs/heads/turk/probe",
		"worktree add --track -b turk/probe " + wt + " origin/turk/probe",
	}
	if !reflect.DeepEqual(*calls, want) {
		t.Errorf("git calls =\n%q\nwant\n%q", *calls, want)
	}
	p, err := readPlan(planPathFor(wt))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(p.PRs) != 1 || p.PRs[0].URL != url || p.PRs[0].Title != "Add probe" {
		t.Errorf("PRs = %+v", p.PRs)
	}
	// A second run finds the worktree and touches nothing.
	*calls = nil
	if err := newFromPR(url); err != nil || len(*calls) != 0 {
		t.Errorf("rerun err = %v, calls = %v", err, *calls)
	}
}

func TestNewFromPRCrossRepo(t *testing.T) {
	w := tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "main", IsCrossRepository: true})
	err := newFromPR("https://github.com/o/cloud/pull/9")
	if err == nil || !strings.Contains(err.Error(), "fork") {
		t.Errorf("err = %v, want cross-repo refusal", err)
	}
	if len(*calls) != 0 {
		t.Errorf("git ran for cross-repo PR: %v", *calls)
	}
	if entries, _ := os.ReadDir(w); len(entries) != 0 {
		t.Errorf("work dir changed: %v", entries)
	}
}

func TestNewFromPRDashBranch(t *testing.T) {
	tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "--upload-pack=x", Title: "evil"})
	err := newFromPR("https://github.com/o/cloud/pull/9")
	if err == nil || !strings.Contains(err.Error(), "invalid head branch") {
		t.Errorf("err = %v, want invalid head branch", err)
	}
	if len(*calls) != 0 {
		t.Errorf("git ran: %v", *calls)
	}
}

// nextPath returns what emitPath last wrote, or "" when nothing was.
func nextPath(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(defaultWorkDir, nextFile))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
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
		if err := os.MkdirAll(filepath.Join(wt, workDirName), 0o755); err != nil {
			return err
		}
		return os.WriteFile(metaPath(wt), []byte("title = [\n"), 0o644)
	}
	if err := newFromStub(stub, "", ""); err == nil {
		t.Fatal("newFromStub succeeded despite a broken worktree plan")
	}
	if got := nextPath(t); got != "" {
		t.Errorf("emitted %q after a failed link", got)
	}

	// Rerun once the checkout exists and its plan is fixed: no second
	// branch, the link completes, and only then the path is emitted.
	if err := os.Mkdir(filepath.Join(wt, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaPath(wt), []byte("title = 'probe'\nstatus = 'open'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := newFromStub(stub, "", ""); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if len(calls) != 1 {
		t.Errorf("branchWorktree calls = %v, want one", calls)
	}
	wp, err := readPlan(metaPath(wt))
	if err != nil || len(wp.Issues) != 1 {
		t.Errorf("worktree plan = %+v, %v", wp, err)
	}
	if got := nextPath(t); got != wt {
		t.Errorf("emitted %q, want %q", got, wt)
	}
}

func TestNewFromStubBadSlug(t *testing.T) {
	tempWorkDir(t)
	stub := stubFixture(t, "a..b", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	err := newFromStub(stub, "", "jay-")
	if err == nil || !strings.Contains(err.Error(), "jay-a..b") {
		t.Errorf("err = %v, want refusal naming the branch", err)
	}
	if len(calls) != 0 {
		t.Errorf("branched with a bad slug: %v", calls)
	}
}

func TestNewFromPRNumericBranch(t *testing.T) {
	tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "4400", Title: "numeric"})
	err := newFromPR("https://github.com/o/cloud/pull/9")
	want := "head branch 4400 would collide with issue stub cloud/4400"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if len(*calls) != 0 {
		t.Errorf("git ran: %v", *calls)
	}
}

func TestNewFromStubRerunWrongBranch(t *testing.T) {
	w := tempWorkDir(t)
	stub := stubFixture(t, "probe", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	wt := filepath.Join(w, "cloud", "probe")
	if err := os.MkdirAll(filepath.Join(wt, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := seedPlan(wt, "probe"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}
	checkoutBranch = func(string) (string, error) { return "someone-else", nil }

	err = newFromStub(stub, "", "")
	if err == nil || !strings.Contains(err.Error(), "someone-else") || !strings.Contains(err.Error(), `"probe"`) {
		t.Errorf("err = %v, want refusal naming both branches", err)
	}
	if after, _ := os.ReadFile(metaPath(wt)); !bytes.Equal(after, before) {
		t.Errorf("linked into someone else's worktree")
	}
	if len(calls) != 0 || nextPath(t) != "" {
		t.Errorf("calls = %v, emitted %q", calls, nextPath(t))
	}
}

func TestNewFromStubNumericBranch(t *testing.T) {
	tempWorkDir(t)
	stub := stubFixture(t, "4400", "cloud")
	var calls []string
	fakeBranchWorktree(t, &calls)
	err := newFromStub(stub, "", "")
	want := "branch 4400 would collide with issue stub cloud/4400"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	if len(calls) != 0 {
		t.Errorf("branched: %v", calls)
	}
}
