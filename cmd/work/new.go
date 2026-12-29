package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

type newCmd struct {
	Arg string `arg:"positional" help:"'.' for worktree, or an issue or PR URL"`

	// -r/-b: create a fresh worktree by branching off an updated main.
	// -b requires a branch name; -r defaults to the current repo.
	Repo   string `arg:"-r,--repo" help:"repo name under <path.repos> (defaults to current)"`
	Branch string `arg:"-b,--branch" help:"create new branch off current main and set up its worktree"`
}

// runNew dispatches on the shape of Arg / flags:
//   - -b <branch>          → branch off updated main and set up worktree
//   - Arg == ""            → print usage
//   - Arg == "."           → worktree from the current branch (or a stub)
//   - issue / PR URL       → issue stub / PR worktree
//   - else                 → refused
func runNew(c *newCmd) error {
	if c.Branch != "" {
		return newFromBranch(c.Repo, c.Branch)
	}
	switch c.Arg {
	case "":
		pterm.Info.Println(`usage: work new <arg>
       work new [-r <repo>] -b <branch>

  work new .                       create worktree from the current branch
  work new <issue-url>             create an issue stub at ~/w/<repo>/<num>
  work new <pr-url>                check out a PR's branch as a worktree
  work new [-r <repo>] .           in a stub: branch <branch_prefix><slug>
  work new -b feat/x               branch off main in current repo, worktree it
  work new -r foo -b feat/x        same, but in <path.repos>/foo

Worktrees only come from the current branch — switch branches first, then
run 'work new .'. To navigate an existing worktree, use 'work' or
'work <name>'.`)
		return nil
	case ".":
		return newFromCurrent(c.Repo)
	}
	if gh.PRURLRe.MatchString(c.Arg) {
		return newFromPR(c.Arg)
	}
	if gh.IssueURLRe.MatchString(c.Arg) {
		made, err := newIssueStub(c.Arg)
		if err != nil {
			return err
		}
		if made.created {
			pterm.Success.Printfln("stub %s %s", made.label, made.title)
		}
		emitPath(made.dir)
		return nil
	}
	return fmt.Errorf("work new takes '.', an issue URL, or a PR URL: open an issue, then work new <issue-url>")
}

// newFromBranch creates a fresh worktree by branching off origin's default
// branch (main, else master) in the repo clone. repo defaults to the current
// repo when empty; the clone is looked up under <path.repos>/<repo>. Fetches
// origin first so the new branch is based on current upstream.
func newFromBranch(repo, branch string) error {
	wtDir, err := branchOffMainDir(repo, branch)
	if err != nil {
		return err
	}
	emitPath(wtDir)
	return nil
}

// branchOffMain is newFromBranch without the navigation, for callers that
// have more to do before the shell may cd into the worktree.
func branchOffMain(repo, branch string) error {
	_, err := branchOffMainDir(repo, branch)
	return err
}

// branchOffMainDir does the work of newFromBranch and returns the new
// worktree dir.
func branchOffMainDir(repo, branch string) (string, error) {
	if branch == "" {
		return "", fmt.Errorf("new: -b <branch> required")
	}
	if repo == "" {
		r, err := currentRepoName()
		if err != nil {
			return "", fmt.Errorf("new -b: no -r and not inside a repo: %w", err)
		}
		repo = r
	}
	// repo names dirs under the repos dir and ~/w.
	if err := plan.ValidRepo(repo); err != nil {
		return "", fmt.Errorf("new -b: %w", err)
	}

	repoDir, err := repoClone(repo)
	if err != nil {
		return "", fmt.Errorf("new -b: %w", err)
	}

	wtDir := path.Join(defaultWorkDir, repo, branchSlug(branch))
	if _, err := os.Stat(wtDir); err == nil {
		return "", fmt.Errorf("worktree already exists: %s", wtDir)
	}
	if err := os.MkdirAll(path.Dir(wtDir), 0o755); err != nil {
		return "", fmt.Errorf("mkdir: %w", err)
	}

	fetch := exec.Command("git", "-C", repoDir, "fetch", "origin")
	fetch.Stdout = os.Stderr
	fetch.Stderr = os.Stderr
	if err := fetch.Run(); err != nil {
		return "", fmt.Errorf("git fetch origin (in %s): %w", repoDir, err)
	}

	base := "origin/main"
	if err := exec.Command("git", "-C", repoDir, "rev-parse", "--verify", base).Run(); err != nil {
		base = "origin/master"
		if err := exec.Command("git", "-C", repoDir, "rev-parse", "--verify", base).Run(); err != nil {
			return "", fmt.Errorf("neither origin/main nor origin/master exists in %s", repoDir)
		}
	}

	add := exec.Command("git", "-C", repoDir,
		"worktree", "add", "--no-track", "-b", branch, wtDir, base)
	add.Stdout = os.Stderr
	add.Stderr = os.Stderr
	if err := add.Run(); err != nil {
		return "", fmt.Errorf("git worktree add: %w", err)
	}

	if err := seedPlan(wtDir, branch); err != nil {
		pterm.Warning.Printfln("seed %s: %v", plan.MetaPath(wtDir), err)
	}

	pterm.Success.Printfln("branched %s off %s → %s", branch, base, wtDir)
	return wtDir, nil
}

// newFromCurrent moves the current branch to ~/w/<repo>/<slug>/ via git worktree.
//
// Inside an issue stub there is no current branch; the worktree is branched
// off main instead (see newFromStub), in repoFlag when given.
func newFromCurrent(repoFlag string) error {
	if cwd, err := os.Getwd(); err == nil {
		if dir, ok := stubForCwd(cwd); ok {
			cfg, err := loadConfig()
			if err != nil {
				return fmt.Errorf("new .: %w", err)
			}
			return newFromStub(dir, repoFlag, cfg.Path.BranchPrefix)
		}
	}
	branch, err := currentBranch(".")
	if err != nil {
		return fmt.Errorf("new .: %w", err)
	}
	if branch == "main" || branch == "master" {
		return fmt.Errorf("already on %s, nothing to move", branch)
	}
	repo, err := currentRepoName()
	if err != nil {
		return fmt.Errorf("new .: %w", err)
	}
	dir := path.Join(defaultWorkDir, repo, branchSlug(branch))
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("worktree already exists: %s", dir)
	}
	if err := os.MkdirAll(path.Dir(dir), 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	// Switch current checkout back to main/master so the branch is free.
	if err := exec.Command("git", "switch", "main").Run(); err != nil {
		if err2 := exec.Command("git", "switch", "master").Run(); err2 != nil {
			return fmt.Errorf("could not switch back to main/master")
		}
	}
	cmd := exec.Command("git", "worktree", "add", dir, branch)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git worktree add: %w", err)
	}
	emitPath(dir)
	return nil
}

// parseDueRaw interprets a --due value and returns the resulting
// time.Time. Empty input is an error. Recognized forms:
//
//   - "today" / "tomorrow"              → that day at midnight (local)
//   - "Nd" / "Nw" (int + d or w)        → now + N days/weeks, midnight
//   - go duration ("2h", "1h30m", ...)  → now + duration, precise time
//   - "YYYY-MM-DD"                      → that date at midnight (local)
//   - "YYYY-MM-DD HH:MM"                → that date+time (local)
//
// Fractional day/week values ("1.5d") are not supported — use hours.
var dayWeekRe = regexp.MustCompile(`^(\d+)([dw])$`)

func parseDueRaw(raw string) (time.Time, error) {
	now := time.Now()
	midnight := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	}
	s := strings.TrimSpace(raw)
	switch strings.ToLower(s) {
	case "":
		return time.Time{}, fmt.Errorf("--due: empty value")
	case "today":
		return midnight(now), nil
	case "tomorrow":
		return midnight(now.AddDate(0, 0, 1)), nil
	}
	if m := dayWeekRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		days := n
		if m[2] == "w" {
			days = n * 7
		}
		return midnight(now.AddDate(0, 0, days)), nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(d), nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--due: unrecognized value %q (want 2h/30m, 3d/1w, today/tomorrow, or YYYY-MM-DD [HH:MM])", raw)
}

// openInEditor launches $EDITOR on file, wiring stdin/stdout/stderr to the
// terminal (via stderr so we don't pollute the stdout cd-path channel).
// Falls back to `vi` when $EDITOR is unset. It refuses without a
// terminal: an unattended run must not hand control to an editor.
func openInEditor(file string) error {
	if !tty.Stdin() {
		return fmt.Errorf("open %s: %w", file, tty.ErrNoTerminal)
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	cmd := exec.Command(editor, file)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("open %s in %s: %w", file, editor, err)
	}
	return nil
}

// prHead is the subset of `gh pr view --json` that newFromPR needs.
type prHead struct {
	HeadRefName         string `json:"headRefName"`
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	Title             string `json:"title"`
}

// ghPRView looks up a PR's head branch. Tests swap it to avoid gh.
var ghPRView = func(prURL string) (prHead, error) {
	out, err := exec.Command("gh", "pr", "view", prURL,
		"--json", "headRefName,headRepositoryOwner,isCrossRepository,title").Output()
	if err != nil {
		return prHead{}, fmt.Errorf("gh pr view %s: %w", prURL, err)
	}
	var h prHead
	if err := json.Unmarshal(out, &h); err != nil {
		return prHead{}, fmt.Errorf("parse gh pr view: %w", err)
	}
	return h, nil
}

// gitRun runs git in dir with output on stderr. Tests swap it to avoid
// real repos.
var gitRun = func(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// prOrigin is originOwnerRepo, swapped out by tests.
var prOrigin = originOwnerRepo

// reposDir is reposRoot, swapped out by tests.
var reposDir = reposRoot

// repoClone returns the checkout new worktrees of repo branch from: the
// clone at <path.repos>/<repo>, else the repo's main checkout found
// through the current dir or a worktree under ~/w/<repo>.
func repoClone(repo string) (string, error) {
	dir := path.Join(reposDir(), repo)
	if isDir(dir) {
		return dir, nil
	}
	if cur, err := currentRepoName(); err == nil && cur == repo {
		if m := mainWorktreePath("."); isDir(m) {
			return m, nil
		}
	}
	matches, _ := filepath.Glob(path.Join(defaultWorkDir, repo, "*"))
	for _, wt := range matches {
		if m := mainWorktreePath(wt); isDir(m) {
			return m, nil
		}
	}
	return "", fmt.Errorf("repo %q not found under %s or through ~/w/%s",
		repo, reposDir(), repo)
}

// newFromPR checks out a same-repo PR's head branch as a worktree at
// ~/w/<repo>/<branch slug>, tracking origin, and records the PR in its
// plan. An existing worktree is just navigated to. Fork PRs are refused.
func newFromPR(prURL string) error {
	owner, repo, _, err := gh.ParseURL(prURL)
	if err != nil {
		return fmt.Errorf("new: %w", err)
	}
	if err := plan.ValidRepo(repo); err != nil {
		return fmt.Errorf("new: %w", err)
	}
	head, err := ghPRView(prURL)
	if err != nil {
		return fmt.Errorf("new: %w", err)
	}
	if head.IsCrossRepository {
		return fmt.Errorf("new: %s is from a fork (%s); check it out by hand",
			prURL, head.HeadRepositoryOwner.Login)
	}
	// The branch name comes from GitHub and is passed to git; a leading
	// dash would be read as an option.
	branch := head.HeadRefName
	if branch == "" || strings.HasPrefix(branch, "-") {
		return fmt.Errorf("new: %s has an invalid head branch %q", prURL, branch)
	}
	// ~/w/<repo>/<digits> is where issue stubs live.
	if _, err := strconv.Atoi(branch); err == nil {
		return fmt.Errorf("new: head branch %s would collide with issue stub %s/%s", branch, repo, branch)
	}
	repoDir, err := repoClone(repo)
	if err != nil {
		return fmt.Errorf("new: %w", err)
	}
	// Only the owner tells two repos of one name apart; never fetch
	// into, or navigate to, a clone of someone else's repo.
	gotOwner, gotRepo, err := prOrigin(repoDir)
	if err != nil {
		return fmt.Errorf("new: %s: %w", repoDir, err)
	}
	if !strings.EqualFold(gotOwner, owner) || !strings.EqualFold(gotRepo, repo) {
		return fmt.Errorf("new: %s is a clone of %s/%s, not %s/%s",
			repoDir, gotOwner, gotRepo, owner, repo)
	}
	wtDir := path.Join(defaultWorkDir, repo, branchSlug(branch))
	if _, err := os.Stat(wtDir); err == nil {
		emitPath(wtDir)
		return nil
	}
	if err := os.MkdirAll(path.Dir(wtDir), 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	refspec := "+refs/heads/" + branch + ":refs/remotes/origin/" + branch
	if err := gitRun(repoDir, "fetch", "origin", "--", refspec); err != nil {
		return fmt.Errorf("new: %w", err)
	}
	// Reuse a local branch of that name; otherwise create one tracking
	// origin so pushes go back to the PR.
	add := []string{"worktree", "add", "--track", "-b", branch, wtDir, "origin/" + branch}
	if gitRun(repoDir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch) == nil {
		add = []string{"worktree", "add", wtDir, branch}
	}
	if err := gitRun(repoDir, add...); err != nil {
		return fmt.Errorf("new: %w", err)
	}
	if _, err := ensurePlanFile(wtDir, branch); err != nil {
		return fmt.Errorf("new: %w", err)
	}
	err = plan.Update(plan.PathFor(wtDir), func(p *plan.Plan) {
		p.PRs = plan.UpsertPR(p.PRs, plan.PR{URL: prURL, Title: head.Title})
	})
	if err != nil {
		return fmt.Errorf("new: %w", err)
	}
	pterm.Success.Printfln("checked out %s → %s", branch, wtDir)
	emitPath(wtDir)
	return nil
}
