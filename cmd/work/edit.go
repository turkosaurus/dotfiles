package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

type editCmd struct {
	Arg    string `arg:"positional" help:"'.' for current worktree; empty → picker"`
	Review bool   `arg:"--review" help:"open .work/review.toml instead"`
	Issue  bool   `arg:"--issue" help:"open the stub of the current plan's first issue"`
	filterSpec
}

// runEdit has two modes:
//   - "."   → open the current plan's .work/meta.toml in $EDITOR
//   - empty → picker over filtered items → open chosen .work/meta.toml
//
// Type/status filters and --all (include closed) apply to picker mode
// via the embedded filterSpec.
func runEdit(c *editCmd) error {
	if c.Issue {
		if c.Arg != "." {
			return fmt.Errorf(`edit --issue: expected "."; got %q`, c.Arg)
		}
		wt, err := currentWorktree()
		if err != nil {
			return fmt.Errorf("edit: %w", err)
		}
		path, err := issueStubPath(wt.Path)
		if err != nil {
			return fmt.Errorf("edit --issue: %w", err)
		}
		return editPlan(path, c.Review)
	}
	if c.Arg == "." {
		return editCurrentPlan(c.Review)
	}
	if c.Arg != "" {
		return fmt.Errorf(`edit: expected "." or empty; got %q`, c.Arg)
	}
	return editPickedPlan(c)
}

// editPickedPlan shows a picker over the filtered inventory (worktrees and
// stubs) and opens the selected item's plan in $EDITOR. A missing plan is
// created on demand.
func editPickedPlan(c *editCmd) error {
	showWT, showCh := c.showKinds()
	items, err := loadInventory(showWT, showCh)
	if err != nil {
		return err
	}
	set, explicit := c.statusFilter()
	items = filterInventory(items, set, explicit)
	if len(items) == 0 {
		pterm.Info.Println("nothing to edit")
		return nil
	}
	it, err := pickInventory(items)
	if err != nil {
		return err
	}
	var planPath string
	switch {
	case it.Worktree != nil:
		if _, err := ensurePlanFile(it.Worktree.Path, it.Worktree.Branch); err != nil {
			return fmt.Errorf("edit: %w", err)
		}
		planPath = plan.PathFor(it.Worktree.Path)
	default:
		return fmt.Errorf("edit: unknown item")
	}
	return editPlan(planPath, c.Review)
}

// issueStubPath returns the stub meta.toml of the first issue in dir's
// plan, where that issue's checklist lives.
func issueStubPath(dir string) (string, error) {
	p, err := plan.Read(plan.PathFor(dir))
	if err != nil {
		return "", err
	}
	if len(p.Issues) == 0 {
		return "", errors.New("no issue in this plan")
	}
	url := p.Issues[0].URL
	sd, err := plan.StubDir(url)
	if err != nil {
		return "", err
	}
	if !plan.IsStub(sd) {
		return "", fmt.Errorf("no stub for %s: work new %s", url, url)
	}
	return plan.MetaPath(sd), nil
}

// editCurrentPlan opens the plan of the current worktree in $EDITOR,
// then validates it and reports parse errors immediately.
func editCurrentPlan(review bool) error {
	wt, err := currentWorktree()
	if err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	if _, err := ensurePlanFile(wt.Path, wt.Branch); err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	return editPlan(plan.PathFor(wt.Path), review)
}

// editPlan opens planPath, or its review.toml when review is set, in
// $EDITOR, then reads the whole plan back and reports parse errors.
// The plan stays locked while the editor is open, so no other work
// command writes underneath the user's buffer.
func editPlan(planPath string, review bool) (err error) {
	unlock, err := plan.Lock(plan.Dir(planPath))
	if err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	defer func() { err = errors.Join(err, unlock()) }()
	target := planPath
	if review {
		p, err := reviewEditPath(planPath)
		if err != nil {
			pterm.Error.Println(err)
			return errPrinted
		}
		target = p
	}
	if err := openInEditor(target); err != nil {
		return err
	}
	if _, err := plan.Read(planPath); err != nil {
		pterm.Error.Printfln("%v", err)
		return errPrinted
	}
	for _, err := range homeWarnings(planPath) {
		pterm.Warning.WithWriter(os.Stderr).Println(
			tty.Escape(fmt.Sprintf("%v (work sync folds it there)", err)))
	}
	return nil
}

// reviewEditPath returns the review.toml next to a meta.toml plan.
func reviewEditPath(planPath string) (string, error) {
	if !plan.IsMetaPath(planPath) {
		return "", plan.ErrUnmigrated
	}
	return plan.ReviewPath(planPath), nil
}

// itemStatus returns the current status of an item (worktree reads .work/meta.toml).
func itemStatus(it inventoryItem) plan.Status {
	if it.Worktree != nil {
		if p, err := plan.Read(plan.PathFor(it.Worktree.Path)); err == nil {
			return p.Status
		}
	}
	return plan.StatusOpen
}

// itemLabel returns the user-facing name of an item.
func itemLabel(it inventoryItem) string {
	if it.Worktree != nil {
		return it.Worktree.String()
	}
	return ""
}
