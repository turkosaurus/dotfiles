package main

import (
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// Roles name what a color means. Callers pick a role, never a raw color,
// so changing what "completed" looks like is a one-line edit here.
// Completed and not planned follow GitHub: purple for merged or completed,
// grey for closed without merging or not planned.
var (
	rolePlain     = pterm.NewStyle()                        // open: terminal default
	roleActive    = pterm.NewStyle(pterm.FgGreen)           // working, mergeable PR
	roleAttention = pterm.NewStyle(pterm.FgYellow)          // waiting, due soon, conflicts
	roleDanger    = pterm.NewStyle(pterm.FgRed)             // broken plan
	roleUrgent    = pterm.NewStyle(pterm.FgRed, pterm.Bold) // overdue
	roleCompleted = pterm.NewStyle(pterm.FgMagenta)         // merged, completed
	roleMuted     = pterm.NewStyle(pterm.FgGray)            // not planned, unknown
	roleWorktree  = pterm.NewStyle(pterm.FgBlue)            // worktree type icon
	roleStub      = pterm.NewStyle(pterm.FgCyan)            // stub type icon
)

// state is how a plan reads at a glance: its status with closed split
// into completed and not planned.
// Broken and unknown cover plans that can't be read.
type state int

const (
	stateUnknown state = iota
	stateBroken
	stateOpen
	stateWaiting
	stateWorking
	stateCompleted
	stateNotPlanned
)

// planState returns p's state. A closed plan is not planned when its PRs
// closed without merging, or its closed issues were all not planned
// or duplicates. Any other closed plan is completed.
func planState(p plan.Plan) state {
	switch p.Status {
	case plan.StatusOpen:
		return stateOpen
	case plan.StatusWaiting:
		return stateWaiting
	case plan.StatusWorking:
		return stateWorking
	case plan.StatusClosed:
		if notPlanned(p) {
			return stateNotPlanned
		}
		return stateCompleted
	}
	return stateUnknown
}

// notPlanned reports whether closed plan p ended without its work landing.
// A merged PR wins over everything; a closed PR or issue reason decides
// the rest.
func notPlanned(p plan.Plan) bool {
	var closedPR bool
	for _, pr := range p.PRs {
		switch strings.ToUpper(pr.State) {
		case "MERGED":
			return false
		case "CLOSED":
			closedPR = true
		}
	}
	if closedPR {
		return true
	}
	var found bool
	for _, iss := range p.Issues {
		if !iss.Closed {
			continue
		}
		if !issueNotPlanned(iss) {
			return false
		}
		found = true
	}
	return found
}

// issueNotPlanned reports whether iss was closed as not planned or a
// duplicate. A closed issue with no recorded reason counts as completed.
func issueNotPlanned(iss plan.Issue) bool {
	return iss.Closed && (iss.Reason == "not_planned" || iss.Reason == "duplicate")
}

// stateStyle returns the role for s.
func stateStyle(s state) *pterm.Style {
	switch s {
	case stateBroken:
		return roleDanger
	case stateWaiting:
		return roleAttention
	case stateWorking:
		return roleActive
	case stateCompleted:
		return roleCompleted
	case stateNotPlanned, stateUnknown:
		return roleMuted
	}
	return rolePlain
}

// stateIcon returns the glyph for s.
func stateIcon(s state) string {
	switch s {
	case stateBroken:
		return iconStatusBroken
	case stateOpen:
		return iconStatusOpen
	case stateWaiting:
		return iconStatusWaiting
	case stateWorking:
		return iconStatusWorking
	case stateCompleted:
		return iconStatusCompleted
	case stateNotPlanned:
		return iconStatusNotPlanned
	}
	return iconStatusUnknown
}

// typeStyle colors the type-icon column: blue for worktrees, cyan for
// stubs (issues without a branch).
func typeStyle(it inventoryItem) *pterm.Style {
	if it.Worktree != nil && it.Worktree.Stub {
		return roleStub
	}
	return roleWorktree
}

// dueStyle colors the due-date cell by urgency. Returns nil when the
// due date is comfortably far out, so the caller can fall back to the
// row's state color.
//
//	no due date          → muted
//	overdue (past)       → urgent
//	due today / tomorrow → attention
//	≥ 2 days out         → nil (caller's default)
func dueStyle(due time.Time) *pterm.Style {
	if due.IsZero() {
		return roleMuted
	}
	d := time.Until(due)
	if d < 0 {
		return roleUrgent
	}
	if d < 48*time.Hour {
		return roleAttention
	}
	return nil
}

// issueStyle returns the role for an issue: completed or muted once closed,
// else from its project column. Columns are free-form on GitHub, so
// common labels are matched case-insensitively.
func issueStyle(iss plan.Issue) *pterm.Style {
	if iss.Closed {
		if issueNotPlanned(iss) {
			return roleMuted
		}
		return roleCompleted
	}
	switch strings.ToLower(iss.Project.Status) {
	case "in progress", "in review", "working":
		return roleActive
	case "waiting", "blocked", "on hold":
		return roleAttention
	case "done", "closed":
		return roleCompleted
	}
	return rolePlain
}

// prStyle returns the role for a PR: completed when merged, muted when
// closed unmerged, else from whether it can merge.
func prStyle(pr plan.PR) *pterm.Style {
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return roleCompleted
	case "CLOSED":
		return roleMuted
	}
	switch strings.ToLower(pr.Mergeable) {
	case "clean", "mergeable":
		return roleActive
	case "conflicting", "dirty":
		return roleAttention
	}
	return rolePlain
}
