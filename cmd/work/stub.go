package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pterm/pterm"
)

// issueURLRe matches a GitHub issue URL, the form `work new` turns into
// a stub.
var issueURLRe = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/issues/\d+/?$`)

// fetchIssue looks up an issue's title and state. Tests swap it to avoid
// the network.
var fetchIssue = func(rawURL string) (Issue, error) {
	iss, _, err := issue(rawURL)
	return iss, err
}

// issueRef parses a GitHub issue URL into its repo and number. PR and
// other URLs are rejected.
func issueRef(rawURL string) (repo string, num int, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, fmt.Errorf("parse url %q: %w", rawURL, err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0, fmt.Errorf("not an issue url: %q", rawURL)
	}
	num, err = strconv.Atoi(parts[3])
	if err != nil {
		return "", 0, fmt.Errorf("bad issue number in %q: %w", rawURL, err)
	}
	return parts[1], num, nil
}

// stubDir returns ~/w/<repo>/<num> for an issue URL.
func stubDir(issueURL string) (string, error) {
	repo, num, err := issueRef(issueURL)
	if err != nil {
		return "", fmt.Errorf("stub dir: %w", err)
	}
	return path.Join(defaultWorkDir, repo, strconv.Itoa(num)), nil
}

// stubWritePlan writes a new stub's plan. Tests swap it to force a
// failed write.
var stubWritePlan = writePlan

// newStub creates the stub directory for iss and writes its meta.toml.
// An existing stub is left untouched and reported as os.ErrExist. When the
// write fails, the directories it created are removed again (only if
// empty), so no half-made stub is left behind.
func newStub(iss Issue, status statusKind, due time.Time) (plan, error) {
	dir, err := stubDir(iss.URL)
	if err != nil {
		return plan{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), workDirMode); err != nil {
		return plan{}, fmt.Errorf("new stub: %w", err)
	}
	// Mkdir, not MkdirAll: it fails atomically when the stub exists.
	if err := os.Mkdir(dir, workDirMode); err != nil {
		return plan{}, fmt.Errorf("new stub %s: %w", dir, err)
	}
	p := defaultPlan(iss.Title)
	p.Status = status
	p.Due = due
	p.Issues = []Issue{iss}
	p.Path = metaPath(dir)
	if err := stubWritePlan(p); err != nil {
		for _, d := range []string{filepath.Join(dir, workDirName), dir} {
			if rerr := os.Remove(d); rerr != nil && !os.IsNotExist(rerr) {
				pterm.Warning.Printfln("clean up %s: %v", d, rerr)
			}
		}
		return plan{}, fmt.Errorf("new stub: %w", err)
	}
	return p, nil
}

// isStub reports whether dir is an issue stub: not a git worktree, named
// with an issue number, and holding a plan whose issue has that number.
func isStub(dir string) bool {
	name := filepath.Base(dir)
	if _, err := strconv.Atoi(name); err != nil || strings.ContainsAny(name, "+-") {
		return false
	}
	if isGitCheckout(dir) {
		return false
	}
	p, err := readPlan(planPathFor(dir))
	if err != nil {
		return false
	}
	for _, iss := range p.Issues {
		if _, num, err := issueRef(iss.URL); err == nil && strconv.Itoa(num) == name {
			return true
		}
	}
	return false
}

// newIssueStub creates the stub for issueURL, titled from GitHub, and
// returns its directory. An existing stub is returned without a fetch; an
// existing directory that is not a valid stub is an error.
func newIssueStub(issueURL string) (string, error) {
	dir, err := stubDir(issueURL)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); err == nil {
		if isStub(dir) {
			return dir, nil
		}
		return "", fmt.Errorf("new: %s exists but is not a stub for %s", dir, issueURL)
	}
	iss, err := fetchIssue(issueURL)
	if err != nil {
		return "", fmt.Errorf("new: %w", err)
	}
	if iss.URL == "" {
		iss.URL = issueURL
	}
	if _, err := newStub(iss, statusOpen, time.Time{}); err != nil {
		if errors.Is(err, os.ErrExist) && isStub(dir) {
			return dir, nil
		}
		return "", err
	}
	repo, num, _ := issueRef(issueURL)
	pterm.Success.Printfln("stub %s:%d %s", repo, num, iss.Title)
	return dir, nil
}

// branchWorktree creates a worktree on a new branch off main without
// navigating to it. Tests swap it to avoid git.
var branchWorktree = branchOffMain

// checkoutBranch reports the branch a checkout is on. Tests swap it to
// avoid git.
var checkoutBranch = currentBranch

// errNoTerminal reports that an interactive prompt had no terminal.
var errNoTerminal = errors.New("no terminal")

// promptSlug asks for a stub's slug on a terminal.
var promptSlug = func() (string, error) {
	if !stdinIsTerminal() {
		return "", errNoTerminal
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
	if !isStub(dir) {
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
	p, err := readPlan(planPathFor(dir))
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
	slug := p.Slug
	if slug == "" {
		slug, err = promptSlug()
		if errors.Is(err, errNoTerminal) || err == nil && slug == "" {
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
func linkStub(stub, wtDir, repo, slug string) error {
	sp, err := readPlan(planPathFor(stub))
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	if len(sp.Issues) == 0 {
		return fmt.Errorf("link stub: %s has no issue", stub)
	}
	iss := sp.Issues[0]
	for _, i := range sp.Issues {
		if _, n, err := issueRef(i.URL); err == nil && strconv.Itoa(n) == filepath.Base(stub) {
			iss = i
			break
		}
	}
	if _, err := ensurePlanFile(wtDir, "", filepath.Base(wtDir)); err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	wp, err := readPlan(planPathFor(wtDir))
	if err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	if !slices.ContainsFunc(wp.Issues, func(i Issue) bool { return i.URL == iss.URL }) {
		// Checklists stay with the stub; the worktree only points back.
		wp.Issues = append(wp.Issues, Issue{URL: iss.URL, Title: iss.Title, Closed: iss.Closed, Project: iss.Project})
		if err := writePlan(wp); err != nil {
			return fmt.Errorf("link stub: %w", err)
		}
	}
	sp.Repo, sp.Slug = repo, slug
	if err := writePlan(sp); err != nil {
		return fmt.Errorf("link stub: %w", err)
	}
	return nil
}
