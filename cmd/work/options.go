package main

import (
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"

	"atomicgo.dev/cursor"
	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// errPrinted signals to main that a subcommand already reported the
// failure, so main should exit 1 without re-printing. Commands that print
// their own per-item errors (validate, sync, edit) return it to fail the
// run without a redundant summary line. Its Error() must be empty: main
// prints any non-empty error, so callers return it unwrapped.
var errPrinted = errors.New("")

// exitError tells main to exit with code without printing anything.
// It carries a child process's exit code through to the shell.
type exitError struct{ code int }

func (e exitError) Error() string { return "" }

// exitWith returns an error that makes main exit with code.
func exitWith(code int) error { return exitError{code: code} }

// log is the structured debug logger. Default level is Info (debug filtered out);
// main flips it to Debug when -v is set. All user-facing output stays on the
// print-style printers (pterm.Info, Success, Warning, Error) for visual parity
// with pickers and tables.
var log = pterm.DefaultLogger.WithLevel(pterm.LogLevelInfo).WithTime(false)

var (
	confirmYes      bool   // set from --yes; bypasses confirmation prompts
	quietMode       bool   // set from -q/--quiet; suppresses INFO and SUCCESS output
	verboseMode     bool   // set from -v/--verbose; unlocks noisier reporting (e.g. sprint's ignored-column breakdown)
	sprintFilterURL string // set from -s/--sprint; only items linked to this project URL survive the picker filter
	// defaultWorkDir is populated once at startup by applyPathConfig
	// (called from setupDirs). The value here is the fallback when
	// config.toml doesn't set path.worktrees.
	defaultWorkDir = path.Join(os.Getenv("HOME"), "w")
)

// applyPathConfig overrides defaultWorkDir from the loaded config. Called
// from setupDirs so all path-consuming code sees the user's choice without
// needing to plumb config through. It is cleaned so a trailing or doubled
// slash cannot defeat the prefix checks in listWorktrees and plan.Write.
func applyPathConfig(c config) {
	dir := defaultWorkDir
	if c.Path.Worktrees != "" {
		dir = c.Path.Worktrees
	}
	setWorkDir(filepath.Clean(dir))
}

// setWorkDir points defaultWorkDir, and plan.WorkDir with it, at dir.
func setWorkDir(dir string) {
	defaultWorkDir = dir
	plan.WorkDir = dir
}

// setSprintFilter loads the configured sprint project URL and stores it
// in sprintFilterURL. Applied by applySprintFilter on every loadInventory
// call. If the config has no project_url, the filter stays inert (all
// items pass) rather than silently hiding everything.
func setSprintFilter() {
	c, err := loadConfig()
	if err != nil || c.Sprint.ProjectURL == "" {
		return
	}
	sprintFilterURL = c.Sprint.ProjectURL
}

// setQuietMode routes INFO/SUCCESS pterm output to io.Discard and flips
// the quietMode global so buffered output paths can skip low-severity
// lines at collect time. WARN and ERROR still hit stderr.
func setQuietMode() {
	quietMode = true
	pterm.Info.Writer = io.Discard
	pterm.Success.Writer = io.Discard
}

// hasSprintLink reports whether the item's plan has any [[issue]] whose
// project.url matches the configured sprint project URL. Used by
// applySprintFilter.
func hasSprintLink(it inventoryItem) bool {
	var issues []plan.Issue
	switch {
	case it.Worktree != nil:
		p, err := plan.Read(plan.PathFor(it.Worktree.Path))
		if err != nil {
			return false
		}
		issues = p.Issues
	}
	for _, i := range issues {
		if i.Project.URL == sprintFilterURL {
			return true
		}
	}
	return false
}

// applySprintFilter narrows items to those linked to the configured
// sprint project. No-op when -s/--sprint wasn't set (sprintFilterURL "").
func applySprintFilter(items []inventoryItem) []inventoryItem {
	if sprintFilterURL == "" {
		return items
	}
	out := items[:0]
	for _, it := range items {
		if hasSprintLink(it) {
			out = append(out, it)
		}
	}
	return out
}

// excludeAtStatus drops items whose current status equals target — the
// "no-op set" filter. Only meaningful for commands with a target status
// (like `set`/`status`); pass "" to disable.
func excludeAtStatus(items []inventoryItem, target plan.Status) []inventoryItem {
	if target == "" {
		return items
	}
	return excludeStatus(items, target)
}

// excludeStatus drops items whose current status equals kind. Distinct
// from excludeAtStatus in that the caller has already decided to filter
// (no empty-string escape hatch). Used by `set` to hide closed items by
// default without leaning on filterInventory's status set.
func excludeStatus(items []inventoryItem, kind plan.Status) []inventoryItem {
	out := items[:0]
	for _, it := range items {
		if itemStatus(it) != kind {
			out = append(out, it)
		}
	}
	return out
}

// filterInventory applies status + sprint filters. Composition rule for
// -s/--sprint depends on whether status flags were set explicitly:
//
//   - statusExplicit=true, -s active  → union: status ∪ non-closed sprint
//     (e.g. `list -wW -s` = waiting + working + everything else in sprint)
//   - statusExplicit=false, -s active → intersect: status ∩ sprint
//     (e.g. `list -s` = default {open,waiting,working} narrowed to sprint)
//   - -s inactive                     → just status
//
// The union case skips closed sprint items unless the caller's status
// set already included plan.StatusClosed (via `--all` or `-c`).
func filterInventory(items []inventoryItem, statusSet map[plan.Status]bool, statusExplicit bool) []inventoryItem {
	statusFiltered := filterByStatus(items, statusSet)
	if sprintFilterURL == "" {
		return statusFiltered
	}
	if !statusExplicit {
		return applySprintFilter(statusFiltered)
	}
	includeClosed := statusSet == nil || statusSet[plan.StatusClosed]
	seen := make(map[string]bool, len(statusFiltered))
	for _, it := range statusFiltered {
		seen[it.key()] = true
	}
	for _, it := range items {
		if seen[it.key()] {
			continue
		}
		if !includeClosed && itemStatus(it) == plan.StatusClosed {
			continue
		}
		if !hasSprintLink(it) {
			continue
		}
		statusFiltered = append(statusFiltered, it)
	}
	return statusFiltered
}

func init() {
	// Badge texts padded to 5 chars, shorter words centered.
	pterm.Debug.Prefix.Text = "DEBUG"
	pterm.Info.Prefix.Text = "INFO "
	pterm.Warning.Prefix.Text = "WARN "
	pterm.Error.Prefix.Text = "ERROR"
	pterm.Success.Prefix.Text = " OK  "

	// Route all pterm output to stderr, so stdout carries only data:
	// tables, plans, receipts, command lines meant to be piped, and the
	// `work init` function the shell evals.
	pterm.Debug.Writer = os.Stderr
	pterm.Info.Writer = os.Stderr
	pterm.Warning.Writer = os.Stderr
	pterm.Error.Writer = os.Stderr
	pterm.Success.Writer = os.Stderr
	pterm.DefaultSpinner.Writer = os.Stderr
	pterm.DefaultProgressbar.Writer = os.Stderr
	// The multi printer ignores its writer and always draws to stdout, so
	// sync uses it only when stdout is a terminal (see live). Spinners hide
	// and show the cursor through this package-level target.
	cursor.SetTarget(os.Stderr)
}
