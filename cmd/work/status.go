package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/footer"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/footersync"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

type statusCmd struct{}

// runStatus prints the current directory's plan.toml. When there is no
// plan.toml in cwd, falls through to `work ls -wW` — a filtered list of
// waiting + working items.
func runStatus(_ *statusCmd) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	planPath := plan.PathFor(cwd)
	if _, err := os.Stat(planPath); err != nil {
		return runList(&listCmd{filterSpec: filterSpec{
			Waiting: true,
			Working: true,
		}})
	}
	v, err := statusOf(cwd)
	if err != nil {
		return err
	}
	printStatus(os.Stdout, v)
	return nil
}

// statusView is what `work status` shows for one plan. Its text comes
// from plans and GitHub, so it is escaped for the terminal.
type statusView struct {
	plan  plan.Plan         // issue checklists read from their stubs
	stubs map[string]string // issue URL → label of the stub it was read from
	ready []string          // issue URLs ready to close
}

// statusOf builds the status view of the plan in dir.
func statusOf(dir string) (statusView, error) {
	p, err := plan.Read(plan.PathFor(dir))
	if err != nil {
		return statusView{}, fmt.Errorf("status: %w", err)
	}
	shown, stubs := withStubChecklists(dir, p)
	v := statusView{plan: escapePlanText(shown), stubs: map[string]string{}}
	for url, label := range stubs {
		v.stubs[tty.Escape(url)] = tty.Escape(label)
	}
	for _, url := range footersync.Ready(p) {
		v.ready = append(v.ready, tty.Escape(url))
	}
	return v, nil
}

// printStatus renders v, then the issues ready to close.
func printStatus(w io.Writer, v statusView) {
	printPlanStatus(w, v.plan, v.stubs)
	printReady(w, v.ready)
}

// withStubChecklists returns p with every issue that has a stub other
// than dir showing the stub's checklist, and the stub label
// (<repo>:<num>) of each such issue by URL.
func withStubChecklists(dir string, p plan.Plan) (plan.Plan, map[string]string) {
	stubs := map[string]string{}
	issues := make([]plan.Issue, len(p.Issues))
	for i, iss := range p.Issues {
		issues[i] = iss
		sd, err := plan.StubDir(iss.URL)
		if err != nil || plan.IsHome(dir, iss.URL) || !plan.IsStub(sd) {
			continue
		}
		home := plan.StubIssue(iss)
		issues[i].Deliverable, issues[i].Change, issues[i].Deploy = home.Deliverable, home.Change, home.Deploy
		repo, num, _ := plan.IssueRef(iss.URL)
		stubs[iss.URL] = fmt.Sprintf("%s:%d", repo, num)
	}
	p.Issues = issues
	return p, stubs
}

// printReady lists issues whose closing PRs are merged and deployed, the
// same lines `work sync` reports. urls are already escaped.
func printReady(w io.Writer, urls []string) {
	if len(urls) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, u := range urls {
		fmt.Fprintf(w, "ready to close: %s\n", u)
	}
}

// statusStyle maps a plan status to its display color.
//
//	open    → white
//	working → green
//	waiting → yellow
//	closed  → red
func statusStyle(s plan.Status) *pterm.Style {
	switch s {
	case plan.StatusWorking:
		return pterm.NewStyle(pterm.FgGreen)
	case plan.StatusWaiting:
		return pterm.NewStyle(pterm.FgYellow)
	case plan.StatusClosed:
		return pterm.NewStyle(pterm.FgRed)
	}
	return pterm.NewStyle(pterm.FgWhite)
}

// printPlanStatus renders p, already escaped, to w: a status-colored
// title line, then issue/PR sections with per-item colors and
// URLs on their own uncolored lines so they can be copied. Checklists
// follow each URL: deliverables, then change items, then deploy items. An
// issue listed in stubs is labelled with its stub, where its checklist
// lives.
func printPlanStatus(w io.Writer, p plan.Plan, stubs map[string]string) {
	st := statusStyle(p.Status)
	title := p.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintln(w, st.Sprintf("%s %s", statusIcon(p.Status), title))

	if len(p.Issues) > 0 {
		fmt.Fprintln(w)
		for _, iss := range p.Issues {
			label := issueStatusLabel(iss)
			fmt.Fprintln(w, statusStyle(issueStatusKind(iss)).Sprintf("%s (%s)", iss.Title, label))
			fmt.Fprintln(w, iss.URL)
			if label, ok := stubs[iss.URL]; ok {
				fmt.Fprintf(w, "  (stub %s)\n", label)
			}
			for _, d := range iss.Deliverable {
				fmt.Fprintf(w, "  %s %s\n", footer.Checkbox(d.Done), d.Text)
			}
			printItems(w, iss.Change)
			printItems(w, iss.Deploy)
		}
	}

	if len(p.PRs) > 0 {
		fmt.Fprintln(w)
		for _, pr := range p.PRs {
			label := pr.Mergeable
			switch strings.ToUpper(pr.State) {
			case "MERGED", "CLOSED":
				label = strings.ToLower(pr.State)
			}
			if label == "" {
				label = pr.State
			}
			fmt.Fprintln(w, statusStyle(prStatusKind(pr)).Sprintf("%s (%s)", pr.Title, label))
			fmt.Fprintln(w, pr.URL)
			printItems(w, pr.Change)
			printItems(w, pr.Deploy)
		}
	}
}

// escapePlanText returns a copy of p with every printed text field
// passed through tty.Escape, since plans and GitHub supply them.
func escapePlanText(p plan.Plan) plan.Plan {
	p.Title = tty.Escape(p.Title)
	issues := make([]plan.Issue, len(p.Issues))
	for i, iss := range p.Issues {
		iss.Title, iss.URL = tty.Escape(iss.Title), tty.Escape(iss.URL)
		iss.Project.Status = tty.Escape(iss.Project.Status)
		ds := make([]plan.Deliverable, len(iss.Deliverable))
		for j, d := range iss.Deliverable {
			d.Text = tty.Escape(d.Text)
			ds[j] = d
		}
		iss.Deliverable = ds
		iss.Change, iss.Deploy = escapeItems(iss.Change), escapeItems(iss.Deploy)
		issues[i] = iss
	}
	p.Issues = issues
	prs := make([]plan.PR, len(p.PRs))
	for i, pr := range p.PRs {
		pr.Title, pr.URL = tty.Escape(pr.Title), tty.Escape(pr.URL)
		pr.Mergeable, pr.State = tty.Escape(pr.Mergeable), tty.Escape(pr.State)
		pr.Change, pr.Deploy = escapeItems(pr.Change), escapeItems(pr.Deploy)
		prs[i] = pr
	}
	p.PRs = prs
	return p
}

func escapeItems(items []plan.Item) []plan.Item {
	out := make([]plan.Item, len(items))
	for i, it := range items {
		it.Action, it.Confirmation = tty.Escape(it.Action), tty.Escape(it.Confirmation)
		it.Jobs = slices.Clone(it.Jobs)
		for j := range it.Jobs {
			it.Jobs[j] = tty.Escape(it.Jobs[j])
		}
		out[i] = it
	}
	return out
}

// printItems renders change or deploy items as
// `[x] action  (confirm: …)  jobs: a, b`, omitting empty parts.
func printItems(w io.Writer, items []plan.Item) {
	for _, it := range items {
		line := footer.Checkbox(it.Done) + " " + it.Action
		if it.Confirmation != "" {
			line += "  (confirm: " + it.Confirmation + ")"
		}
		if len(it.Jobs) > 0 {
			line += "  jobs: " + strings.Join(it.Jobs, ", ")
		}
		fmt.Fprintf(w, "  %s\n", line)
	}
}

// issueStatusLabel prefers the project-board column when set, since
// that's the sprint status (e.g. "In Progress"). Falls back to a plain
// open/closed derived from the boolean.
func issueStatusLabel(iss plan.Issue) string {
	if iss.Project.Status != "" {
		return iss.Project.Status
	}
	if iss.Closed {
		return "closed"
	}
	return "open"
}

// issueStatusKind maps an issue's project column (or closed flag) to
// one of our four plan statuses for coloring. Project columns are
// free-form on GitHub, so we match on common labels case-insensitively.
func issueStatusKind(iss plan.Issue) plan.Status {
	if iss.Closed {
		return plan.StatusClosed
	}
	switch strings.ToLower(iss.Project.Status) {
	case "in progress", "in review", "working":
		return plan.StatusWorking
	case "waiting", "blocked", "on hold":
		return plan.StatusWaiting
	case "done", "closed":
		return plan.StatusClosed
	}
	return plan.StatusOpen
}

// prStatusKind maps a PR's mergeable/state to one of our four
// plan statuses for coloring. mergeable wins when set; state is the
// fallback (MERGED/CLOSED → closed, else open).
func prStatusKind(pr plan.PR) plan.Status {
	switch strings.ToLower(pr.Mergeable) {
	case "clean", "mergeable":
		return plan.StatusWorking
	case "conflicting", "dirty":
		return plan.StatusWaiting
	case "draft":
		return plan.StatusOpen
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED", "CLOSED":
		return plan.StatusClosed
	}
	return plan.StatusOpen
}
