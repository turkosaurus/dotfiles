package main

import (
	"fmt"
	"io"

	"os"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

type validateCmd struct {
	Arg string `arg:"positional" help:"'.' for the current plan (default)"`
	All bool   `arg:"-a,--all" help:"validate every plan under ~/w"`
}

type brokenPlan struct {
	path string
	err  error
}

// runValidate has two modes:
//   - default / "." → validate the current plan
//   - --all         → walk every .work/meta.toml under ~/w and report errors
func runValidate(c *validateCmd) error {
	if !c.All {
		if c.Arg != "" && c.Arg != "." {
			return fmt.Errorf(`validate: expected "." or --all; got %q`, c.Arg)
		}
		return validateCurrent()
	}
	return validateAll()
}

// validateCurrent parses the current worktree's .work/meta.toml and reports.
func validateCurrent() error {
	wt, err := currentWorktree()
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	if wt.Unmigrated {
		pterm.Error.Printfln("%s: %v", wt, plan.ErrUnmigrated)
		return errPrinted
	}
	planPath := plan.PathFor(wt.Path)
	if _, err := plan.Read(planPath); err != nil {
		pterm.Error.Printfln("%v", err)
		return errPrinted
	}
	pterm.Success.Printfln("%s: ok", wt)
	return nil
}

// validateAll walks every plan under ~/w, prints parse errors, and
// reports dirs that still have only a legacy plan.toml.
func validateAll() error {
	broken, err := findBrokenPlans()
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	wts, err := listWorktrees()
	if err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	old := unmigrated(wts)
	printUnmigrated(os.Stderr, old)
	if len(broken) == 0 && len(old) == 0 {
		pterm.Info.Println("all plans parse ok")
		return nil
	}
	for _, b := range broken {
		pterm.Error.Printfln("%v", b.err)
	}
	return errPrinted
}

// unmigrated returns the dirs in wts that still have only a legacy
// plan.toml.
func unmigrated(wts []worktree) []worktree {
	var out []worktree
	for _, wt := range wts {
		if wt.Unmigrated {
			out = append(out, wt)
		}
	}
	return out
}

// printUnmigrated prints one line per unmigrated dir.
func printUnmigrated(w io.Writer, wts []worktree) {
	for _, wt := range wts {
		fmt.Fprintf(w, "%s: %v\n", wt, plan.ErrUnmigrated)
	}
}

// findBrokenPlans scans every worktree and stub plan and returns those
// that fail to parse. Missing files are not broken.
func findBrokenPlans() ([]brokenPlan, error) {
	var out []brokenPlan

	// One per ~/w/<repo>/<branch> or ~/w/<repo>/<num>.
	wtMatches, err := plan.Glob()
	if err != nil {
		return nil, fmt.Errorf("glob worktree plans: %w", err)
	}
	for _, m := range wtMatches {
		if _, err := plan.Read(m); err != nil {
			out = append(out, brokenPlan{path: plan.FailedFile(err, m), err: err})
		}
	}

	return out, nil
}

// warnIfBroken prints a one-line warning if any plan is broken. Called
// automatically at the end of mutating commands (sync, edit, status) so the
// user doesn't have to remember to run `work validate`.
func warnIfBroken() {
	broken, err := findBrokenPlans()
	if err != nil || len(broken) == 0 {
		return
	}
	pterm.Warning.Printfln("%d plan(s) have parse errors — run `work validate` for details", len(broken))
}
