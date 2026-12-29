package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"slices"
	"strings"
	"sync"

	"atomicgo.dev/keyboard/keys"
	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

type rmCmd struct {
	Name string `arg:"positional" help:"worktree name (empty → multiselect picker; . → current)"`
}

type cleanCmd struct {
	DryRun bool `arg:"-n,--dry-run" help:"show what would be removed"`
}

// runRm removes worktrees: .work/ is copied to ~/w/.trash, then git
// worktree remove, then emit the main path when the cwd went with it.
// Empty name opens a multiselect picker over worktrees; named or "." →
// single worktree, no picker, and a confirm (see decideRm).
func runRm(c *rmCmd) error {
	if c.Name != "" {
		wt, err := selectWorktree(c.Name)
		switch {
		case err == nil:
			if wt.Main {
				return fmt.Errorf("rm: %s is a main checkout; it is never removed", wt)
			}
			if !decideRm(wt) {
				return fmt.Errorf("rm: cancelled")
			}
			return processRm(inventoryItem{Worktree: &wt})
		case c.Name != ".":
			return fmt.Errorf("rm: %w", err)
		}
		// "." outside a worktree (main repo, ~/w/t, $HOME): offer the
		// picker instead of failing.
		pterm.Info.Printfln("rm: %v; pick instead", err)
	}

	items, err := loadInventory(true, false)
	if err != nil {
		return fmt.Errorf("rm: %w", err)
	}
	items = slices.DeleteFunc(applySprintFilter(items), func(it inventoryItem) bool {
		return it.Worktree != nil && it.Worktree.Main
	})
	if len(items) == 0 {
		return fmt.Errorf("rm: nothing matches the current filters")
	}

	labels := formatLabels(items)
	byLabel := make(map[string]inventoryItem, len(items))
	for i, it := range items {
		byLabel[labels[i]] = it
	}
	sel, err := pterm.DefaultInteractiveMultiselect.
		WithOptions(labels).
		WithFilter(true).
		WithMaxHeight(pickerHeight()).
		WithKeySelect(keys.Tab).
		WithKeyConfirm(keys.Enter).
		Show()
	if err != nil {
		return fmt.Errorf("rm: %w", err)
	}
	if len(sel) == 0 {
		pterm.Info.Println("rm: nothing selected")
		return nil
	}
	if !confirm(fmt.Sprintf("rm %d item(s)?", len(sel))) {
		return fmt.Errorf("rm: cancelled")
	}
	for _, label := range sel {
		if err := processRm(byLabel[label]); err != nil {
			pterm.Warning.Printfln("rm %s: %v", label, err)
		}
	}
	return nil
}

// processRm removes the chosen worktree after a .work/ backup. The caller
// has confirmed. Stubs are never offered here.
func processRm(it inventoryItem) error {
	if it.Worktree == nil || it.Worktree.Stub {
		return fmt.Errorf("rm: not a worktree")
	}
	if it.Worktree.Main {
		return fmt.Errorf("rm: %s is a main checkout; it is never removed", *it.Worktree)
	}
	wt := *it.Worktree
	mainDir := mainWorktreePath(wt.Path)
	trash, err := removeWithBackup(wt)
	if err != nil {
		return err
	}
	reportPreserved(trash)
	pterm.Success.Printfln("removed %s", wt)
	// If our cwd was the removed tree, emit main so the shell cds out.
	if cwd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(cwd); err != nil && mainDir != "" {
			emitPath(mainDir)
		}
	}
	return nil
}

// runClean walks all worktrees, collects ones whose PR is merged or closed and
// whose tree is clean, previews them, and (unless --dry-run) confirms before
// acting. Worktrees are removed; a main checkout is never removed, but
// returns to its default branch and drops the finished one.
func runClean(c *cleanCmd) error {
	wts, err := listWorktrees()
	if err != nil {
		return fmt.Errorf("clean: %w", err)
	}

	type candidate struct {
		wt    worktree
		label string // "merged" or "closed"
	}
	type check struct {
		wt    worktree
		label string // empty → skipped
		skip  string // reason (empty = candidate)
	}

	// Collect phase: parallel PR lookups with progress bar.
	bar, _ := pterm.DefaultProgressbar.WithTotal(len(wts)).WithTitle("checking PRs").Start()
	checks := make([]check, len(wts))
	var wg sync.WaitGroup
	for i, wt := range wts {
		wg.Add(1)
		go func(i int, wt worktree) {
			defer wg.Done()
			defer bar.Increment()
			if wt.onDefault() {
				checks[i] = check{wt: wt, skip: "main/master"}
				return
			}
			if isDirty(wt.Path) {
				checks[i] = check{wt: wt, skip: "dirty"}
				return
			}
			owner, repo, err := originOwnerRepo(wt.Path)
			if err != nil {
				checks[i] = check{wt: wt, skip: "no origin"}
				return
			}
			info, err := gh.PRForBranch(owner, repo, wt.Branch)
			if err != nil {
				checks[i] = check{wt: wt, skip: fmt.Sprintf("pr lookup: %v", err)}
				return
			}
			if info == nil {
				checks[i] = check{wt: wt, skip: "no PR"}
				return
			}
			if info.State != "MERGED" && info.State != "CLOSED" {
				checks[i] = check{wt: wt, skip: "PR " + strings.ToLower(info.State)}
				return
			}
			checks[i] = check{wt: wt, label: strings.ToLower(info.State)}
		}(i, wt)
	}
	wg.Wait()
	_, _ = bar.Stop()

	// Surface skips of note; collect candidates.
	var candidates []candidate
	for _, ch := range checks {
		switch {
		case ch.skip == "dirty":
			pterm.Warning.Printfln("skip | %s:%s dirty working tree", ch.wt.Repo, ch.wt.Branch)
		case strings.HasPrefix(ch.skip, "pr lookup"):
			pterm.Warning.Printfln("skip | %s:%s %s", ch.wt.Repo, ch.wt.Branch, ch.skip)
		case ch.skip != "":
			log.Debug("skip", log.Args("wt", ch.wt.Path, "reason", ch.skip))
		default:
			candidates = append(candidates, candidate{wt: ch.wt, label: ch.label})
		}
	}

	if len(candidates) == 0 {
		pterm.Info.Println("nothing to clean")
		return nil
	}

	// Preview phase: list what will be removed or switched.
	for _, cand := range candidates {
		pterm.Info.Printfln("would %s | %s:%s %s",
			cleanVerb(cand.wt), cand.wt.Repo, cand.wt.Branch, cand.label)
	}
	if c.DryRun {
		return nil
	}

	// Confirm phase.
	if !confirm(fmt.Sprintf("clean %d worktrees?", len(candidates))) {
		return fmt.Errorf("clean cancelled")
	}

	// Act phase.
	for _, cand := range candidates {
		act := cleanRemove
		if cand.wt.Main {
			act = finishMain
		}
		if err := act(cand.wt); err != nil {
			pterm.Warning.Printfln("FAIL %s: %v", cand.wt, err)
			continue
		}
		pterm.Success.Printfln("%s | %s:%s %s",
			cleanVerb(cand.wt), cand.wt.Repo, cand.wt.Branch, cand.label)
	}
	return nil
}

// cleanVerb names what clean does to wt in its preview and log lines.
func cleanVerb(wt worktree) string {
	if wt.Main {
		return "switch"
	}
	return "rm"
}

// finishMain returns a main checkout from a finished branch to its
// default branch, fast-forwards it, and deletes the finished branch.
// Tests swap it to avoid git.
var finishMain = gitFinishMain

// gitFinishMain is finishMain against git. The delete uses branch -d, so
// a branch whose commits never reached the default branch is kept.
func gitFinishMain(wt worktree) error {
	def, err := defaultBranch(wt.Path)
	if err != nil {
		return fmt.Errorf("finish %s: %w", wt, err)
	}
	steps := [][]string{
		{"switch", def},
		{"pull", "--ff-only"},
		{"branch", "-d", wt.Branch},
	}
	for _, args := range steps {
		cmd := exec.Command("git", append([]string{"-C", wt.Path}, args...)...)
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

// defaultBranch returns the local name of origin's default branch for the
// repo at dir: origin/HEAD when set, else main, else master.
func defaultBranch(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir,
		"symbolic-ref", "--short", "refs/remotes/origin/HEAD").Output()
	if err == nil {
		if b, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "origin/"); ok {
			return b, nil
		}
	}
	for _, b := range []string{"main", "master"} {
		ref := "refs/remotes/origin/" + b
		if exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref).Run() == nil {
			return b, nil
		}
	}
	return "", fmt.Errorf("no default branch: neither origin/main nor origin/master exists")
}

// selectWorktree resolves a target worktree from a name (empty → picker,
// "." → current cwd's worktree, otherwise a rel path or branch slug).
func selectWorktree(name string) (worktree, error) {
	switch name {
	case "":
		return pickWorktree()
	case ".":
		return currentWorktree()
	}
	return resolveWorktree(name)
}

// currentWorktree returns the worktree that contains the current cwd.
func currentWorktree() (worktree, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return worktree{}, err
	}
	if _, ok := plan.Subpath(defaultWorkDir, cwd); !ok {
		return worktree{}, fmt.Errorf("not inside a worktree under %s", defaultWorkDir)
	}
	wts, err := listWorktrees()
	if err != nil {
		return worktree{}, err
	}
	for _, w := range wts {
		if _, ok := plan.Subpath(w.Path, cwd); ok {
			return w, nil
		}
	}
	return worktree{}, fmt.Errorf("cwd is not a known worktree")
}

// resolveWorktree finds a worktree by name — either "<repo>/<slug>" (rel to
// ~/w) or a bare branch slug (searched across repos, current repo first).
func resolveWorktree(name string) (worktree, error) {
	wts, err := listWorktrees()
	if err != nil {
		return worktree{}, err
	}
	target := path.Join(defaultWorkDir, name)
	for _, w := range wts {
		if w.Path == target {
			return w, nil
		}
	}
	slug := branchSlug(name)
	// prefer current repo
	if repo, err := currentRepoName(); err == nil {
		for _, w := range wts {
			if w.Repo == repo && (branchSlug(w.Branch) == slug || path.Base(w.Path) == slug) {
				return w, nil
			}
		}
	}
	// fall back to any repo
	for _, w := range wts {
		if branchSlug(w.Branch) == slug || path.Base(w.Path) == slug {
			return w, nil
		}
	}
	return worktree{}, fmt.Errorf("no worktree matching %q", name)
}

// decideWorktreeRm asks to confirm removing wt (--yes answers it).
func decideWorktreeRm(wt worktree) bool {
	return confirm(fmt.Sprintf("rm %s? (.work is backed up to ~/w/.trash)", wt))
}

// closeMergedWorktree is the sync-side counterpart to `work rm` for
// worktrees whose PR reached a terminal state (merged or closed): it
// backs up .work/ (see preservePending), removes the git worktree, and —
// when the tool's cwd was inside the removed tree — writes the repo's
// main worktree as the next cd-target so the shim can jump the user out.
//
// reason is "merged" or "closed" — used only for the log line.
//
// This runs from post-sync, sequentially, so parallel git operations
// don't step on each other.
func closeMergedWorktree(wt worktree, reason string) error {
	if reason == "" {
		reason = "closed"
	}
	mainDir := mainWorktreePath(wt.Path)
	trash, err := removeWithBackup(wt)
	if err != nil {
		return err
	}
	pterm.Success.Printfln("closed %s (PR %s)", wt, reason)
	reportPreserved(trash)
	if cwd, err := os.Getwd(); err == nil {
		if _, statErr := os.Stat(cwd); statErr != nil && mainDir != "" {
			emitPath(mainDir)
		}
	}
	return nil
}

// decideRm confirms a named `work rm`. Tests swap it to skip the prompt.
var decideRm = decideWorktreeRm

// removeWithBackup is the one way a worktree is removed: preservePending
// copies .work/ to ~/w/.trash, then the checkout is removed. A failed copy
// aborts before removal. A failed removal leaves the copy in place, and
// the worktree still exists.
func removeWithBackup(wt worktree) (trashCopy, error) {
	trash, err := preservePending(wt)
	if err != nil {
		return trashCopy{}, fmt.Errorf("back up %s: %w", wt, err)
	}
	if err := removeWorktree(wt); err != nil {
		return trash, fmt.Errorf("remove %s: %w", wt, err)
	}
	return trash, nil
}

// cleanRemove removes one `work clean` candidate (its PR merged or
// closed), backing up .work/ the way auto-close does.
func cleanRemove(wt worktree) error {
	trash, err := removeWithBackup(wt)
	if err != nil {
		return err
	}
	reportPreserved(trash)
	return nil
}

// reportPreserved logs where preservePending copied a worktree's .work/,
// and the legacy files it skipped.
func reportPreserved(trash trashCopy) {
	for _, p := range trash.skipped {
		pterm.Warning.Printfln("not backed up: %s is not a regular file", tty.Escape(p))
	}
	if trash.dir != "" {
		pterm.Success.Printfln("backed up .work → %s", plan.RelPath(trash.dir))
	}
}

// removeWorktree removes a worktree's checkout. Tests swap it to avoid git.
// Callers go through removeWithBackup so .work/ is copied first.
var removeWorktree = gitRemoveWorktree

// gitRemoveWorktree runs `git worktree remove` and cleans up an empty repo parent.
func gitRemoveWorktree(wt worktree) error {
	cmd := exec.Command("git", "-C", wt.Path, "worktree", "remove", wt.Path)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git worktree remove: %w", err)
	}
	_ = os.Remove(path.Dir(wt.Path)) // ignore — non-empty is fine
	return nil
}

// mainWorktreePath returns the main worktree of the repo containing dir, or "" on failure.
// Uses `--porcelain` so paths with spaces are handled correctly (the first
// `worktree <path>` block in the output is always the main tree).
func mainWorktreePath(dir string) string {
	out, err := exec.Command("git", "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			return p
		}
	}
	return ""
}

// isDirty reports whether the working tree at dir has uncommitted changes.
func isDirty(dir string) bool {
	if err := exec.Command("git", "-C", dir, "diff", "--quiet").Run(); err != nil {
		return true
	}
	if err := exec.Command("git", "-C", dir, "diff", "--cached", "--quiet").Run(); err != nil {
		return true
	}
	return false
}
