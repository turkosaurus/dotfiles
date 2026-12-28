package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// filterSpec is the shared set of flags for commands that pick from
// inventory (list, pick, edit, status). Embedded via arg tags so the
// short/long flags appear on each command's --help with one wording.
// Owns the default "closed hidden" rule and the explicit-vs-default
// detection needed by filterInventory's -s union/intersect composition.
type filterSpec struct {
	Stubs     bool `arg:"-t,--stub" help:"only issue stubs"`
	Worktrees bool `arg:"-b,--branch" help:"only offer worktree branches"`
	Open      bool `arg:"-o,--open" help:"status=open"`
	Waiting   bool `arg:"-w,--waiting" help:"status=waiting"`
	Working   bool `arg:"-W,--working" help:"status=working"`
	Closed    bool `arg:"-c,--closed" help:"status=closed"`
	All       bool `arg:"-a,--all" help:"include closed items"`
}

// statusFilter returns the effective status set + whether the caller
// set at least one flag explicitly. The bool feeds filterInventory's
// intersect-vs-union rule for -s/--sprint.
//
// Precedence:
//   - --all           → (nil, false)     — everything, no filter
//   - any status flag → (explicit set, true)
//   - no flags        → ({open,waiting,working}, false) — closed hidden
func (f *filterSpec) statusFilter() (map[plan.Status]bool, bool) {
	if f.All {
		return nil, false
	}
	set := map[plan.Status]bool{}
	if f.Open {
		set[plan.StatusOpen] = true
	}
	if f.Waiting {
		set[plan.StatusWaiting] = true
	}
	if f.Working {
		set[plan.StatusWorking] = true
	}
	if f.Closed {
		set[plan.StatusClosed] = true
	}
	if len(set) == 0 {
		return map[plan.Status]bool{
			plan.StatusOpen:    true,
			plan.StatusWaiting: true,
			plan.StatusWorking: true,
		}, false
	}
	return set, true
}

// showKinds returns (showWorktrees, showStubs) based on -b/-t. Neither
// flag → both. Used by every embedder to gate loadInventory.
func (f *filterSpec) showKinds() (bool, bool) {
	return !f.Stubs || f.Worktrees, !f.Worktrees || f.Stubs
}

type listCmd struct {
	filterSpec
}

// Nerd-font icons — octicons for the type + status glyphs. All in the
// U+F400–F533 octicon range that your git-branch icon lives in, so if that
// renders, these should too.
const (
	iconWorktree = ""      // U+F418 nf-oct-git_branch
	iconStub     = "\uf24a" // nf-fa-sticky_note_o: issue stub, not started

	iconStatusOpen    = "" // nf-fa-circle_o (empty circle)
	iconStatusWaiting = "" // nf-fa-clock_o — waiting
	iconStatusWorking = "" // nf-oct-issue_opened (small dot in circle) — working
	iconStatusClosed  = "" // nf-fa-check_circle_o (check in circle) — closed
	iconStatusBroken  = "" // nf-fa-times_circle_o (X in circle)
	iconStatusUnknown = "" // nf-fa-question_circle
)

// typeStyle colors the type-icon column: cyan for worktrees (they map
// to git branches), magenta for stubs (issues without a branch).
func typeStyle(it inventoryItem) *pterm.Style {
	if it.Worktree != nil && it.Worktree.Stub {
		return pterm.NewStyle(pterm.FgMagenta)
	}
	return pterm.NewStyle(pterm.FgCyan)
}

// dueStyle colors the due-date cell by urgency. Returns nil when the
// due date is missing or comfortably far out, so the caller can fall
// back to the row's status color.
//
//	overdue (past)       → red bold
//	due today / tomorrow → yellow
//	≥ 2 days out         → nil (caller's default)
func dueStyle(due time.Time) *pterm.Style {
	if due.IsZero() {
		return nil
	}
	d := time.Until(due)
	if d < 0 {
		return pterm.NewStyle(pterm.FgRed, pterm.Bold)
	}
	if d < 48*time.Hour {
		return pterm.NewStyle(pterm.FgYellow)
	}
	return nil
}

// statusIcon maps a plan.Status to a nerd-font glyph. Unknown → · placeholder.
func statusIcon(s plan.Status) string {
	switch s {
	case plan.StatusOpen:
		return iconStatusOpen
	case plan.StatusWaiting:
		return iconStatusWaiting
	case plan.StatusWorking:
		return iconStatusWorking
	case plan.StatusClosed:
		return iconStatusClosed
	}
	return iconStatusUnknown
}

// inventoryItem is a picker/list entry: a worktree or an issue stub
// (Worktree.Stub). PRIndex selects which [[pr]] a worktree row shows; -1
// means the worktree as a whole.
type inventoryItem struct {
	Worktree *worktree
	PRIndex  int
}

// key returns a stable identifier for the item — the worktree's path.
// Used to key caches.
func (it inventoryItem) key() string {
	if it.Worktree != nil {
		return it.Worktree.Path
	}
	return ""
}

// row renders an item as columns for the summary table.
func (it inventoryItem) row() []string {
	if it.Worktree != nil {
		r := worktreeRow(*it.Worktree, it.PRIndex)
		// Titles come from plans and GitHub; never let them drive the terminal.
		// Only the name column holds them: the icons are ours, and private
		// use runes that tty.Escape would rewrite.
		r[2] = tty.Escape(r[2])
		return r
	}
	return []string{"", iconStatusUnknown, "", "?"}
}

// formatLabels renders picker labels with the name column padded to the widest
// value. Layout: [type] [status] [name] [age] — name is the filterable column.
// Long name columns are truncated with an ellipsis so labels fit within the
// terminal width (no wrapping into an ugly second line). Each label is
// colored per the item's status.
func formatLabels(items []inventoryItem) []string {
	if len(items) == 0 {
		return nil
	}
	rows := make([][]string, len(items))
	nameW := 0
	for i, it := range items {
		rows[i] = it.row()
		if l := runeLen(rows[i][2]); l > nameW {
			nameW = l
		}
	}
	// Space claimed by everything except the name column.
	// Layout: `[ ] icon  status  <name>  due` with 2-space separators.
	const (
		multiselectPrefix = 4 // "[ ] "
		icon              = 1
		status            = 1
		due               = 4 // e.g. "+1mo"
		sep               = 2 // between each of the 4 columns → 3 seps
		margin            = 3 // right-edge safety
		fixed             = multiselectPrefix + icon + status + due + 3*sep + margin
	)
	term := pterm.GetTerminalWidth()
	maxName := term - fixed
	if maxName < 10 { // paranoid floor for very narrow terminals
		maxName = 10
	}
	if nameW > maxName {
		nameW = maxName
	}
	labels := make([]string, len(items))
	for i, r := range rows {
		cells := []string{r[0], r[1], truncateRunes(r[2], nameW), r[3]}
		colorRow(cells, items[i])
		// Pad the name in a second pass — coloring wraps it in ANSI
		// codes that %-*s would count against the width.
		pad := nameW - runeLen(truncateRunes(r[2], nameW))
		if pad < 0 {
			pad = 0
		}
		labels[i] = fmt.Sprintf("%s  %s  %s%s  %s",
			cells[0], cells[1], cells[2], strings.Repeat(" ", pad), cells[3])
	}
	return labels
}

// pickerHeight sizes an interactive picker to the current terminal, leaving
// margin for the title, filter input, and prompt line. Floors at 10 so tiny
// terminals still show a usable window.
func pickerHeight() int {
	const margin = 6
	h := pterm.GetTerminalHeight() - margin
	if h < 10 {
		return 10
	}
	return h
}

// truncateRunes returns s truncated to at most max visible runes,
// replacing the last rune with an ellipsis when clipped. Assumes single-
// width glyphs (matches runeLen).
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(runes[:max-1]) + "…"
}

// runeLen counts visible runes (approx — assumes single-width glyphs).
func runeLen(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}

// filterByStatus keeps items whose plan.status is in the set. Worktrees
// without a .work/meta.toml (or with an unparseable one) are treated as status
// "open". Run `work validate` to see broken plans explicitly.
// A nil set means no filter (return everything).
func filterByStatus(items []inventoryItem, set map[plan.Status]bool) []inventoryItem {
	if set == nil {
		return items
	}
	out := items[:0]
	for _, it := range items {
		if set[itemStatus(it)] {
			out = append(out, it)
		}
	}
	return out
}

// loadInventory returns worktrees and/or issue stubs per the flags, one
// item per directory; expandPRs splits worktrees into one row per PR for
// display. Nothing under ~/w/t is read. Callers
// apply status/sprint filters via filterInventory (or applySprintFilter
// directly for callers without status filters) so composition rules
// stay uniform. See filterInventory for the -s union/intersect logic.
//
// Items are sorted by due-date ascending (soonest/overdue first), then
// by mtime descending as a tiebreak. Items with no due date sink to the
// end. See itemDue for how due-date is resolved per item.
func loadInventory(showWT, showStubs bool) ([]inventoryItem, error) {
	var items []inventoryItem
	if showWT || showStubs {
		wts, err := listWorktrees()
		if err != nil {
			return nil, fmt.Errorf("worktrees: %w", err)
		}
		for i := range wts {
			wt := wts[i] // copy so &wt is stable
			if wt.Unmigrated || wt.Stub && !showStubs || !wt.Stub && !showWT {
				continue
			}
			items = append(items, inventoryItem{Worktree: &wt, PRIndex: -1})
		}
	}
	sortByDue(items)
	return items, nil
}

// expandPRs replaces each worktree item that has [[pr]] entries with one
// item per PR, in order, so every PR is visible and searchable in the
// picker and list. All of a worktree's items share its directory.
func expandPRs(items []inventoryItem) []inventoryItem {
	out := make([]inventoryItem, 0, len(items))
	for _, it := range items {
		if it.Worktree == nil || it.Worktree.Stub {
			out = append(out, it)
			continue
		}
		p, err := plan.Read(plan.PathFor(it.Worktree.Path))
		if err != nil || len(p.PRs) == 0 {
			out = append(out, it)
			continue
		}
		for i := range p.PRs {
			it.PRIndex = i
			out = append(out, it)
		}
	}
	return out
}

// sortByDue orders items in place: earliest due first, no-due last.
// Tiebreak within same due date (and among no-due items) is mtime
// descending so recently-touched items surface first. Pairs item+due+mt
// into a single struct before sorting so due/mt travel with the item
// during swaps (parallel arrays go stale — sort permutes items but not
// the sidecar slices).
func sortByDue(items []inventoryItem) {
	type keyed struct {
		it  inventoryItem
		due time.Time
		mt  time.Time
	}
	rows := make([]keyed, len(items))
	for i, it := range items {
		d, m := itemDueAndMtime(it)
		rows[i] = keyed{it: it, due: d, mt: m}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		iZero, jZero := rows[i].due.IsZero(), rows[j].due.IsZero()
		if iZero != jZero {
			return !iZero
		}
		if !iZero && !rows[i].due.Equal(rows[j].due) {
			return rows[i].due.Before(rows[j].due)
		}
		return rows[i].mt.After(rows[j].mt)
	})
	for i, r := range rows {
		items[i] = r.it
	}
}

// itemDueAndMtime returns (due, mtime) for the item: due from its plan
// (zero if missing/broken) and the worktree mtime. Batched so sortByDue
// avoids two plan reads per worktree.
func itemDueAndMtime(it inventoryItem) (time.Time, time.Time) {
	if it.Worktree != nil {
		if p, err := plan.Read(plan.PathFor(it.Worktree.Path)); err == nil {
			return p.Due, it.Worktree.Mtime
		}
		return time.Time{}, it.Worktree.Mtime
	}
	return time.Time{}, time.Time{}
}

// runList renders a unified table of worktrees and issue stubs.
// Type flags (-t stubs, -b worktrees) narrow by kind; status flags
// (-o/-w/-W/-c) narrow by status.
func runList(c *listCmd) error {
	if wts, err := listWorktrees(); err == nil {
		printUnmigrated(os.Stderr, unmigrated(wts))
	}
	items, err := loadInventory(c.showKinds())
	if err != nil {
		return err
	}
	set, explicit := c.statusFilter()
	items = expandPRs(filterInventory(items, set, explicit))
	if len(items) == 0 {
		pterm.Info.Println("nothing found")
		return nil
	}

	rows := pterm.TableData{{"", "", "name", "due"}}
	for _, it := range items {
		rows = append(rows, it.row())
	}
	truncateTableNames(rows)
	// Color cells after truncation so runeLen sees plain runes. Per
	// column: type = typeStyle, status/name = row's status color, due
	// = dueStyle (urgency) or status color if not urgent.
	for i, it := range items {
		colorRow(rows[i+1], it)
	}
	return pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}

// colorRow applies per-cell coloring to a 4-column row in place. Cell
// indexes: 0 type, 1 status, 2 name, 3 due.
func colorRow(r []string, it inventoryItem) {
	if len(r) < 4 {
		return
	}
	status := statusStyle(itemStatus(it))
	r[0] = typeStyle(it).Sprint(r[0])
	r[1] = status.Sprint(r[1])
	r[2] = status.Sprint(r[2])
	due, _ := itemDueAndMtime(it)
	if ds := dueStyle(due); ds != nil {
		r[3] = ds.Sprint(r[3])
	} else {
		r[3] = status.Sprint(r[3])
	}
}

// truncateTableNames clips the name column (index 2) of each row so the
// table fits the current terminal width. See the fixed-column breakdown
// in formatLabels; the table uses " | " (3 chars) between columns
// instead of the picker's 2-space gap, and has no multiselect prefix.
// The header row is included in the width scan so the "name" header
// itself doesn't get squeezed.
func truncateTableNames(rows pterm.TableData) {
	const (
		icon    = 1
		status  = 1
		due     = 4 // e.g. "+1mo"
		sep     = 3 // " | " between each of the 4 columns → 3 seps
		margin  = 1
		fixed   = icon + status + due + 3*sep + margin
		nameCol = 2
	)
	term := pterm.GetTerminalWidth()
	maxName := term - fixed
	if maxName < 10 {
		maxName = 10
	}
	for i := range rows {
		if len(rows[i]) <= nameCol {
			continue
		}
		if runeLen(rows[i][nameCol]) > maxName {
			rows[i][nameCol] = truncateRunes(rows[i][nameCol], maxName)
		}
	}
}

// row schema: [type_icon, status_icon, name, due]
//   - type_icon: git-branch (worktree) or note (issue stub)
//   - status_icon: nerd-font glyph for open/pending/done (· if unknown)
//   - name: the filterable column, parts joined by two spaces:
//     stub     <repo>:<num>  <slug>  <issue title>
//     worktree <repo>:<branch>  #<issue num>  <PR title, or plan title>
//     Empty parts are omitted.
//   - due: offset to the plan's due date

func worktreeRow(wt worktree, prIndex int) []string {
	icon := iconWorktree
	if wt.Stub {
		icon = iconStub
	}
	status := iconStatusUnknown
	name := wt.String()
	var due time.Time
	pp := plan.PathFor(wt.Path)
	if _, err := os.Stat(pp); err == nil {
		if p, err := plan.Read(pp); err == nil {
			status = statusIcon(p.Status)
			due = p.Due
			if wt.Stub {
				name = joinName(name, p.Slug, stubIssueTitle(p, wt.Branch))
			} else {
				name = joinName(name, issueNumTag(p), worktreeTitle(p, prIndex))
			}
		} else {
			status = iconStatusBroken
		}
	}
	return []string{icon, status, name, dueOffset(due)}
}

// joinName joins the non-empty name parts with two spaces.
func joinName(parts ...string) string {
	kept := parts[:0:0]
	for _, s := range parts {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, "  ")
}

// stubIssueTitle returns the title of the stub's own issue (number num),
// falling back to the plan title.
func stubIssueTitle(p plan.Plan, num string) string {
	for _, iss := range p.Issues {
		if _, n, err := plan.IssueRef(iss.URL); err == nil && strconv.Itoa(n) == num && iss.Title != "" {
			return iss.Title
		}
	}
	return p.Title
}

// issueNumTag returns `#<num>` for the plan's first [[issue]], or "".
func issueNumTag(p plan.Plan) string {
	if len(p.Issues) == 0 {
		return ""
	}
	if _, _, n, err := gh.ParseURL(p.Issues[0].URL); err == nil {
		return "#" + strconv.Itoa(n)
	}
	return ""
}

// worktreeTitle returns PR prIndex's title, or the plan title when the
// row is not for a PR or that PR has no title.
func worktreeTitle(p plan.Plan, prIndex int) string {
	if prIndex >= 0 && prIndex < len(p.PRs) && p.PRs[prIndex].Title != "" {
		return p.PRs[prIndex].Title
	}
	return p.Title
}
