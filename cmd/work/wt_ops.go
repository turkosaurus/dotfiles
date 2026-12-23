package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"

	"atomicgo.dev/keyboard/keys"
	"github.com/pterm/pterm"
)

type rmCmd struct {
	Name string `arg:"positional" help:"worktree name (empty → multiselect picker; . → current)"`
}

type cleanCmd struct {
	DryRun bool `arg:"-d,--dry-run" help:"show what would be removed"`
}

// runRm removes worktrees: git worktree remove, then emit the main path
// when the cwd went with it. Pending tasks[] are preserved first (see
// decideWorktreeRm). Empty name opens a multiselect picker over worktrees;
// named or "." → single worktree, no picker.
func runRm(c *rmCmd) error {
	if c.Name != "" {
		wt, err := selectWorktree(c.Name)
		switch {
		case err == nil:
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
	items = applySprintFilter(items)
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

// processRm removes the chosen worktree, preserving pending tasks[] first
// unless the user chose to drop them. Stubs are never offered here.
func processRm(it inventoryItem) error {
	if it.Worktree == nil || it.Worktree.Stub {
		return fmt.Errorf("rm: not a worktree")
	}
	wt := *it.Worktree
	mainDir := mainWorktreePath(wt.Path)
	action, err := decideRm(wt)
	if err != nil {
		return err
	}
	if action == rmCancel {
		return fmt.Errorf("cancelled")
	}
	// "close with tasks" still backs up .work/; it only skips the stub.
	stub, trash, err := removeWithBackup(wt, action == rmPreserve)
	if err != nil {
		return err
	}
	reportPreserved(stub, trash)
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
// actually removing.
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
			if wt.Branch == "main" || wt.Branch == "master" {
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
			info, err := prForBranch(owner, repo, wt.Branch)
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

	// Preview phase: list what will be removed.
	for _, cand := range candidates {
		pterm.Info.Printfln("would rm | %s:%s %s",
			cand.wt.Repo, cand.wt.Branch, cand.label)
	}
	if c.DryRun {
		return nil
	}

	// Confirm phase.
	if !confirm(fmt.Sprintf("remove %d worktrees?", len(candidates))) {
		return fmt.Errorf("clean cancelled")
	}

	// Remove phase.
	for _, cand := range candidates {
		if err := cleanRemove(cand.wt); err != nil {
			pterm.Warning.Printfln("FAIL %s: %v", cand.wt, err)
			continue
		}
		pterm.Success.Printfln("rm | %s:%s %s",
			cand.wt.Repo, cand.wt.Branch, cand.label)
	}
	return nil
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
	if !strings.HasPrefix(cwd+"/", defaultWorkDir+"/") {
		return worktree{}, fmt.Errorf("not inside a worktree under %s", defaultWorkDir)
	}
	wts, err := listWorktrees()
	if err != nil {
		return worktree{}, err
	}
	for _, w := range wts {
		if cwd == w.Path || strings.HasPrefix(cwd+"/", w.Path+"/") {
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

// rmAction is the caller-selected outcome for a `work rm` on a worktree
// that still has open tasks in tasks[].
type rmAction int

const (
	rmPreserve  rmAction = iota // keep tasks in the issue stub or ~/w/.trash, then remove
	rmCloseWith                 // remove worktree, drop tasks with it
	rmCancel                    // don't remove
)

// decideWorktreeRm inspects wt's plan for pending tasks. If any exist,
// it prints them and prompts: keep them (in the issue's stub when the
// plan has an issue, else a ~/w/.trash copy of .work/), close with them,
// or cancel. With no tasks (or no readable plan) it returns rmPreserve,
// which is then a no-op. Honors --yes by defaulting to rmPreserve.
func decideWorktreeRm(wt worktree) (rmAction, error) {
	p, err := readPlan(planPathFor(wt.Path))
	if err != nil || len(p.Tasks) == 0 {
		return rmPreserve, nil
	}
	pterm.Warning.Printfln("%d task(s) left open on %s:", len(p.Tasks), relPath(wt.Path))
	for _, t := range p.Tasks {
		line := strings.SplitN(strings.TrimSpace(t), "\n", 2)[0]
		if line == "" {
			continue
		}
		pterm.Println("  • " + line)
	}
	if confirmYes {
		return rmPreserve, nil
	}
	optKeep := "back up to ~/w/.trash (default)"
	if _, ok := stubIssue(p); ok {
		optKeep = "keep tasks in issue stub (default)"
	}
	const (
		optClose  = "close with tasks"
		optCancel = "cancel"
	)
	opt, err := pterm.DefaultInteractiveSelect.
		WithOptions([]string{optKeep, optClose, optCancel}).
		WithDefaultOption(optKeep).
		Show()
	if err != nil {
		return rmCancel, fmt.Errorf("prompt: %w", err)
	}
	switch opt {
	case optClose:
		return rmCloseWith, nil
	case optCancel:
		return rmCancel, nil
	}
	return rmPreserve, nil
}

// closeMergedWorktree is the sync-side counterpart to `work rm` for
// worktrees whose PR reached a terminal state (merged or closed): it
// preserves any pending tasks[] (see preservePending), removes the git
// worktree, and — when the tool's cwd was inside the removed tree —
// writes the next cd-target so the shim can jump the user out cleanly:
// the issue stub when tasks went there, else the repo's main worktree.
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
	stub, trash, err := removeWithBackup(wt, true)
	if err != nil {
		return err
	}
	pterm.Success.Printfln("closed %s (PR %s)", wt, reason)
	reportPreserved(stub, trash)
	if cwd, err := os.Getwd(); err == nil {
		if _, statErr := os.Stat(cwd); statErr != nil {
			target := mainDir
			if stub != "" {
				target = stub
			}
			if target != "" {
				emitPath(target)
			}
		}
	}
	return nil
}

// decideRm asks how to treat pending tasks on `work rm`. Tests swap it to
// skip the prompt.
var decideRm = decideWorktreeRm

// removeWithBackup is the one way a worktree is removed: preservePending
// copies .work/ to ~/w/.trash (and, with mergeTasks, moves pending tasks
// into the issue stub), then the checkout is removed. A failed copy aborts
// before removal. A failed removal leaves the copy and any stub merge in
// place; both are harmless or idempotent, and the worktree still exists.
func removeWithBackup(wt worktree, mergeTasks bool) (stub, trash string, err error) {
	stub, trash, err = preservePending(wt, mergeTasks)
	if err != nil {
		return "", "", fmt.Errorf("back up %s: %w", wt, err)
	}
	if err := removeWorktree(wt); err != nil {
		return stub, trash, fmt.Errorf("remove %s: %w", wt, err)
	}
	return stub, trash, nil
}

// cleanRemove removes one `work clean` candidate (its PR merged or
// closed), keeping pending tasks the way auto-close does.
func cleanRemove(wt worktree) error {
	stub, trash, err := removeWithBackup(wt, true)
	if err != nil {
		return err
	}
	reportPreserved(stub, trash)
	return nil
}

// reportPreserved logs where preservePending put a worktree's tasks and
// .work/ copy.
func reportPreserved(stub, trash string) {
	if stub != "" {
		pterm.Success.Printfln("pending tasks kept → %s", relPath(stub))
	}
	if trash != "" {
		pterm.Success.Printfln("backed up .work → %s", relPath(trash))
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

// relPath returns dir relative to ~/w (falls back to dir if it's outside).
func relPath(dir string) string {
	if strings.HasPrefix(dir, defaultWorkDir+"/") {
		return strings.TrimPrefix(dir, defaultWorkDir+"/")
	}
	return dir
}
