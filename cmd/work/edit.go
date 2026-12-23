package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/pterm/pterm"
)

type editCmd struct {
	Arg    string `arg:"positional" help:"'.' for current worktree; empty → picker"`
	Review bool   `arg:"--review" help:"open .work/review.toml instead"`
	Issue  bool   `arg:"--issue" help:"open the stub of the current plan's first issue"`
	filterSpec
}

// runEdit has two modes:
//   - "."   → open the current plan's .work/meta.toml in $EDITOR
//   - empty → picker over filtered items → open chosen plan.toml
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
		if _, err := ensurePlanFile(it.Worktree.Path, it.Worktree.String(), it.Worktree.Branch); err != nil {
			return fmt.Errorf("edit: %w", err)
		}
		planPath = planPathFor(it.Worktree.Path)
	default:
		return fmt.Errorf("edit: unknown item")
	}
	return editPlan(planPath, c.Review)
}

// issueStubPath returns the stub meta.toml of the first issue in dir's
// plan, where that issue's checklist lives.
func issueStubPath(dir string) (string, error) {
	p, err := readPlan(planPathFor(dir))
	if err != nil {
		return "", err
	}
	if len(p.Issues) == 0 {
		return "", errors.New("no issue in this plan")
	}
	url := p.Issues[0].URL
	sd, err := stubDir(url)
	if err != nil {
		return "", err
	}
	if !isStub(sd) {
		return "", fmt.Errorf("no stub for %s: work new %s", url, url)
	}
	return metaPath(sd), nil
}

// editCurrentPlan opens the plan of the current worktree in $EDITOR,
// then validates it and reports parse errors immediately.
func editCurrentPlan(review bool) error {
	wt, err := currentWorktree()
	if err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	if _, err := ensurePlanFile(wt.Path, wt.String(), wt.Branch); err != nil {
		return fmt.Errorf("edit: %w", err)
	}
	return editPlan(planPathFor(wt.Path), review)
}

// editPlan opens planPath, or its review.toml when review is set, in
// $EDITOR, then reads the whole plan back and reports parse errors.
func editPlan(planPath string, review bool) error {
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
	if _, err := readPlan(planPath); err != nil {
		pterm.Error.Printfln("%v", err)
		return errPrinted
	}
	homeWarnings(os.Stderr, planPath)
	return nil
}

// reviewEditPath returns the review.toml next to a meta.toml plan.
func reviewEditPath(planPath string) (string, error) {
	if !isMetaPath(planPath) {
		return "", errUnmigrated
	}
	return reviewPathFor(planPath), nil
}

// itemStatus returns the current status of an item (worktree reads plan.toml).
func itemStatus(it inventoryItem) statusKind {
	if it.Worktree != nil {
		if p, err := readPlan(planPathFor(it.Worktree.Path)); err == nil {
			return p.Status
		}
	}
	return statusOpen
}

// itemLabel returns the user-facing name of an item.
func itemLabel(it inventoryItem) string {
	if it.Worktree != nil {
		return it.Worktree.String()
	}
	return ""
}
