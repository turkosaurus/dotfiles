package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"atomicgo.dev/keyboard/keys"
	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

type setCmd struct {
	// filterSpec provides -o/-w/-W/-c (dual-use: target status *and*
	// implicit self-exclusion input), -t/-b (picker type filter), and
	// -a/--all (include closed items in the picker).
	filterSpec

	// due-date override; empty (flag not passed) → no change,
	// "none"/"-"/"clear" → clear the due field, else parseDueRaw
	Due string `arg:"-d,--due" help:"set selected → due (2h, 3d, tomorrow, ...; 'none' clears)"`

	// Direct target: '.' → current worktree, else resolve as a worktree
	// name. When set, skip the picker and apply the change to just that
	// one item.
	Name string `arg:"positional" help:"worktree name or '.' (empty → multiselect picker)"`
}

// target resolves the status flag (may be empty plan.Status if none set)
// and the due-date override. The bool return signals a clear-due
// request: when true, the caller should delete the .due field on each
// item rather than setting it. Returns an error when nothing was
// requested or when parsing fails.
func (c *setCmd) target() (plan.Status, time.Time, bool, error) {
	s, err := pickStatusFlag(c.Open, c.Waiting, c.Working, c.Closed, "")
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("set: %w", err)
	}
	var due time.Time
	var clear bool
	switch strings.ToLower(strings.TrimSpace(c.Due)) {
	case "":
		// flag not passed — no due change
	case "none", "-", "clear":
		clear = true
	default:
		due, err = parseDueRaw(c.Due)
		if err != nil {
			return "", time.Time{}, false, fmt.Errorf("set: %w", err)
		}
	}
	if s == "" && due.IsZero() && !clear {
		return "", time.Time{}, false, fmt.Errorf("set: need one of -o/-w/-W/-c or --due")
	}
	return s, due, clear, nil
}

// pickStatusFlag resolves at most one of the four status booleans into a
// plan.Status. Zero flags returns fallback (the caller's default). More than
// one flag returns an error.
func pickStatusFlag(open, waiting, working, closed bool, fallback plan.Status) (plan.Status, error) {
	var picks []plan.Status
	if open {
		picks = append(picks, plan.StatusOpen)
	}
	if waiting {
		picks = append(picks, plan.StatusWaiting)
	}
	if working {
		picks = append(picks, plan.StatusWorking)
	}
	if closed {
		picks = append(picks, plan.StatusClosed)
	}
	switch len(picks) {
	case 0:
		return fallback, nil
	case 1:
		return picks[0], nil
	default:
		return "", fmt.Errorf("only one of -o/-w/-W/-c may be set")
	}
}

// runSet prompts multiselect over the filtered inventory and applies
// the target status and/or due-date to each selected item. When a name
// (or ".") is passed as a positional, the picker is bypassed and the
// changes are applied to just that worktree.
func runSet(c *setCmd) error {
	target, due, clear, err := c.target()
	if err != nil {
		return err
	}

	if c.Name != "" {
		wt, err := selectWorktree(c.Name)
		if err != nil {
			return fmt.Errorf("set: %w", err)
		}
		it := inventoryItem{Worktree: &wt}
		if err := applyStatusDue(it, target, due, clear); err != nil {
			return fmt.Errorf("set: %w", err)
		}
		pterm.Success.Printfln("%s → %s", wt, describeChange(target, due, clear))
		warnIfBroken()
		return nil
	}

	showWT, showCh := c.showKinds()

	items, err := loadInventory(showWT, showCh)
	if err != nil {
		return err
	}
	items = applySprintFilter(items)
	// Hide closed unless --all (same default as list/pick), then exclude
	// items already at target (a set-to-self no-op). Both filters degrade
	// gracefully: --all leaves closed in; target=="" leaves everything in.
	if !c.All {
		items = excludeStatus(items, plan.StatusClosed)
	}
	items = excludeAtStatus(items, target)
	if len(items) == 0 {
		pterm.Info.Println("nothing to update")
		return nil
	}

	labels := formatLabels(items)
	byLabel := make(map[string]inventoryItem, len(items))
	for i, it := range items {
		byLabel[labels[i]] = it
	}

	// Space is reserved for the filter's text input, so we can't use it for
	// toggle. Swap pterm's defaults so Enter confirms (matching shell
	// intuition) and Tab toggles.
	sel, err := pterm.DefaultInteractiveMultiselect.
		WithOptions(labels).
		WithFilter(true).
		WithMaxHeight(pickerHeight()).
		WithKeySelect(keys.Tab).
		WithKeyConfirm(keys.Enter).
		Show()
	if err != nil {
		return fmt.Errorf("set: %w", err)
	}
	if len(sel) == 0 {
		pterm.Info.Println("nothing selected")
		return nil
	}

	change := describeChange(target, due, clear)
	if !confirm(fmt.Sprintf("apply to %d items → %s?", len(sel), change)) {
		return fmt.Errorf("set: cancelled")
	}

	for _, label := range sel {
		it := byLabel[label]
		if err := applyStatusDue(it, target, due, clear); err != nil {
			pterm.Warning.Printfln("FAIL %s: %v", label, err)
			continue
		}
		pterm.Success.Printfln("%s → %s", label, change)
	}
	warnIfBroken()
	return nil
}

// describeChange formats the "→ ..." tail for status/due output. Emits
// "status=<s>", "due=<t>", "due=cleared", or a combination joined by a
// comma.
func describeChange(target plan.Status, due time.Time, clear bool) string {
	var parts []string
	if target != "" {
		parts = append(parts, string(target))
	}
	switch {
	case clear:
		parts = append(parts, "due=cleared")
	case !due.IsZero():
		parts = append(parts, fmt.Sprintf("due=%s", due.Format("2006-01-02 15:04")))
	}
	if len(parts) == 0 {
		return "(no change)"
	}
	return strings.Join(parts, ", ")
}

// applyStatusDue applies whichever of status/due is set to the item's
// plan, via yq. When clear is true, the .due field is deleted rather
// than set. Status and due changes can be applied in one call, under
// the plan's lock.
func applyStatusDue(it inventoryItem, target plan.Status, due time.Time, clear bool) (err error) {
	if it.Worktree == nil {
		return fmt.Errorf("unknown item type")
	}
	if _, err := ensurePlanFile(it.Worktree.Path, it.Worktree.Branch); err != nil {
		return err
	}
	unlock, err := plan.Lock(it.Worktree.Path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	if target != "" {
		if err := setStatus(it, target); err != nil {
			return err
		}
	}
	if clear {
		return setDue(it, time.Time{}, true)
	}
	if !due.IsZero() {
		return setDue(it, due, false)
	}
	return nil
}

// setDue writes (or clears) the due-date on the plan file. When clear is
// true the .due field is removed via yq's del(); otherwise it's set to
// due formatted as RFC3339 (yq re-emits it as native TOML datetime).
func setDue(it inventoryItem, due time.Time, clear bool) error {
	if it.Worktree == nil {
		return fmt.Errorf("unknown item type")
	}
	if _, err := ensurePlanFile(it.Worktree.Path, it.Worktree.Branch); err != nil {
		return err
	}
	planPath := plan.PathFor(it.Worktree.Path)
	expr := fmt.Sprintf(`.due = "%s"`, due.Format(time.RFC3339))
	if clear {
		expr = `del(.due)`
	}
	cmd := exec.Command("yq", "-p", "toml", "-o", "toml", "-i", expr, planPath)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("yq due: %w", err)
	}
	return nil
}

// setStatus yq-edits the status in the item's plan (worktree or stub),
// seeding a plan via ensurePlanFile when missing.
func setStatus(it inventoryItem, target plan.Status) error {
	if it.Worktree == nil {
		return fmt.Errorf("unknown item type")
	}
	if _, err := ensurePlanFile(it.Worktree.Path, it.Worktree.Branch); err != nil {
		return err
	}
	planPath := plan.PathFor(it.Worktree.Path)
	cmd := exec.Command("yq", "-p", "toml", "-o", "toml", "-i",
		fmt.Sprintf(`.status = "%s"`, target), planPath)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("yq: %w", err)
	}
	return nil
}
