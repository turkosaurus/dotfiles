package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// fetchIssue looks up an issue's title and state. Tests swap it to avoid
// the network.
var fetchIssue = func(rawURL string) (plan.Issue, error) {
	iss, _, err := gh.Issue(rawURL)
	return iss, err
}

// madeStub is what newIssueStub did, for the caller to report.
type madeStub struct {
	dir     string
	created bool   // false when the stub already existed
	label   string // <repo>:<num>
	title   string // escaped: it comes from GitHub
}

// newIssueStub creates the stub for issueURL, titled from GitHub. An
// existing stub is returned without a fetch; an existing directory that
// is not a valid stub is an error.
func newIssueStub(issueURL string) (madeStub, error) {
	dir, err := plan.StubDir(issueURL)
	if err != nil {
		return madeStub{}, err
	}
	if _, err := os.Stat(dir); err == nil {
		if plan.IsStub(dir) {
			return madeStub{dir: dir}, nil
		}
		return madeStub{}, fmt.Errorf("new: %s exists but is not a stub for %s", dir, issueURL)
	}
	iss, err := fetchIssue(issueURL)
	if err != nil {
		return madeStub{}, fmt.Errorf("new: %w", err)
	}
	if iss.URL == "" {
		iss.URL = issueURL
	}
	if _, err := plan.NewStub(iss, plan.StatusOpen, time.Time{}); err != nil {
		if errors.Is(err, os.ErrExist) && plan.IsStub(dir) {
			return madeStub{dir: dir}, nil
		}
		return madeStub{}, err
	}
	repo, num, _ := plan.IssueRef(issueURL)
	return madeStub{dir: dir, created: true, label: fmt.Sprintf("%s:%d", repo, num),
		title: tty.Escape(iss.Title)}, nil
}

// branchWorktree creates a worktree on a new branch off main without
// navigating to it. Tests swap it to avoid git.
var branchWorktree = branchOffMain

// checkoutBranch reports the branch a checkout is on. Tests swap it to
// avoid git.
var checkoutBranch = currentBranch

// promptSlug asks for a stub's slug on a terminal.
var promptSlug = func() (string, error) {
	if !tty.Stdin() {
		return "", fmt.Errorf("prompt for slug: %w", tty.ErrNoTerminal)
	}
	fmt.Fprint(os.Stderr, "slug: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read slug: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// pickRepo offers the repos under ~/w that hold at least one git worktree.
var pickRepo = func() (string, error) {
	wts, err := listWorktrees()
	if err != nil {
		return "", err
	}
	var repos []string
	for _, wt := range wts {
		if !wt.Stub && isGitWorktree(wt.Path) && !slices.Contains(repos, wt.Repo) {
			repos = append(repos, wt.Repo)
		}
	}
	if len(repos) == 0 {
		return "", fmt.Errorf("no repos with worktrees under %s; pass -r <repo>", defaultWorkDir)
	}
	slices.Sort(repos)
	sel, err := pterm.DefaultInteractiveSelect.
		WithOptions(repos).
		WithFilter(true).
		WithMaxHeight(pickerHeight()).
		Show()
	if err != nil {
		return "", fmt.Errorf("pick repo: %w", err)
	}
	return sel, nil
}

// stubBranch names the branch a stub's worktree is created on.
func stubBranch(prefix, slug string) string {
	return prefix + slug
}

// stubForCwd returns the stub directory holding cwd, when cwd is inside
// an issue stub ~/w/<repo>/<num>.
func stubForCwd(cwd string) (string, bool) {
	rel, err := filepath.Rel(defaultWorkDir, cwd)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	parts := strings.SplitN(rel, string(filepath.Separator), 3)
	if len(parts) < 2 {
		return "", false
	}
	dir := filepath.Join(defaultWorkDir, parts[0], parts[1])
	if !plan.IsStub(dir) {
		return "", false
	}
	return dir, true
}

// newFromStub branches a worktree for the stub at dir. The repo is repo
// when given, else the stub's recorded repo, else picked. The branch is
// prefix + the stub's slug, prompted for when unset, and must pass
// `git check-ref-format --branch`. The new worktree gets the stub's issue,
// and the stub records the repo and slug used. When the checkout already
// exists (an earlier run failed to link), only the link is redone. The
// path is emitted only after the link succeeds.
func newFromStub(dir, repo, prefix string) error {
	p, err := plan.Read(plan.PathFor(dir))
	if err != nil {
		return fmt.Errorf("new .: %w", err)
	}
	if repo == "" {
		repo = p.Repo
	}
	if repo == "" {
		if repo, err = pickRepo(); err != nil {
			return fmt.Errorf("new .: %w", err)
		}
	}
	// meta.toml can be hand-edited, and repo names a dir.
	if err := plan.ValidRepo(repo); err != nil {
		return fmt.Errorf("new .: %w", err)
	}
	slug := p.Slug
	if slug == "" {
		slug, err = promptSlug()
		if errors.Is(err, tty.ErrNoTerminal) || err == nil && slug == "" {
			return fmt.Errorf("new .: set a slug: work meta get | jq '.slug=\"x\"' | work meta put")
		}
		if err != nil {
			return fmt.Errorf("new .: %w", err)
		}
	}
	branch := stubBranch(prefix, slug)
	if err := gitRun("", "check-ref-format", "--branch", branch); err != nil {
		return fmt.Errorf("new .: invalid branch name %q from slug %q: %w", branch, slug, err)
	}
	// ~/w/<repo>/<digits> is where issue stubs live.
	if _, err := strconv.Atoi(branchSlug(branch)); err == nil {
		return fmt.Errorf("new .: branch %s would collide with issue stub %s/%s",
			branch, repo, branchSlug(branch))
	}
	wtDir := path.Join(defaultWorkDir, repo, branchSlug(branch))
	if isGitCheckout(wtDir) {
		// A rerun after a failed link; only finish it in our own branch.
		got, err := checkoutBranch(wtDir)
		if err != nil {
			return fmt.Errorf("new .: %s: %w", wtDir, err)
		}
		if got != branch {
			return fmt.Errorf("new .: %s is on branch %q, not %q; not linking the stub into it",
				wtDir, got, branch)
		}
	} else if err := branchWorktree(repo, branch); err != nil {
		return err
	}
	if err := linkStub(dir, wtDir, repo, slug); err != nil {
		return err
	}
	emitPath(wtDir)
	return nil
}

// linkStub adds the stub's own issue to the worktree's plan (once) and
// records repo and slug in the stub, so the next `work .` asks nothing.
// Both plans are locked from their read through their write.
func linkStub(stub, wtDir, repo, slug string) (err error) {
	unlockStub, err := plan.Lock(stub)
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	defer func() { err = errors.Join(err, unlockStub()) }()
	sp, err := plan.Read(plan.PathFor(stub))
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	if len(sp.Issues) == 0 {
		return fmt.Errorf("link stub: %s has no issue", stub)
	}
	iss := sp.Issues[0]
	for _, i := range sp.Issues {
		if _, n, err := plan.IssueRef(i.URL); err == nil && strconv.Itoa(n) == filepath.Base(stub) {
			iss = i
			break
		}
	}
	if _, err := ensurePlanFile(wtDir, filepath.Base(wtDir)); err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	unlockWT, err := plan.Lock(wtDir)
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	defer func() { err = errors.Join(err, unlockWT()) }()
	wp, err := plan.Read(plan.PathFor(wtDir))
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	if !slices.ContainsFunc(wp.Issues, func(i plan.Issue) bool { return i.URL == iss.URL }) {
		// Checklists stay with the stub; the worktree only points back.
		wp.Issues = append(wp.Issues, plan.Issue{URL: iss.URL, Title: iss.Title, Closed: iss.Closed, Project: iss.Project})
		if err := plan.Write(wp); err != nil {
			return fmt.Errorf("link stub: %w", err)
		}
	}
	sp.Repo, sp.Slug = repo, slug
	if err := plan.Write(sp); err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	return nil
}
