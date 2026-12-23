package main

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/pterm/pterm"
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
	planPath := planPathFor(cwd)
	if _, err := os.Stat(planPath); err != nil {
		return runList(&listCmd{filterSpec: filterSpec{
			Waiting: true,
			Working: true,
		}})
	}
	return printStatus(os.Stdout, cwd)
}

// printStatus prints the plan in dir with each linked issue's checklist
// read from its stub, then the issues ready to close.
func printStatus(w io.Writer, dir string) error {
	p, err := readPlan(planPathFor(dir))
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	shown, stubs := withStubChecklists(dir, p)
	if err := printPlanStatus(w, shown, stubs); err != nil {
		return err
	}
	printReady(w, readyIssues(p))
	return nil
}

// withStubChecklists returns p with every issue that has a stub other
// than dir showing the stub's checklist, and the stub label
// (<repo>:<num>) of each such issue by URL.
func withStubChecklists(dir string, p plan) (plan, map[string]string) {
	stubs := map[string]string{}
	issues := make([]Issue, len(p.Issues))
	for i, iss := range p.Issues {
		issues[i] = iss
		sd, err := stubDir(iss.URL)
		if err != nil || isHome(dir, iss.URL) || !isStub(sd) {
			continue
		}
		home := stubIssueFor(iss)
		issues[i].Deliverable, issues[i].Change, issues[i].Deploy = home.Deliverable, home.Change, home.Deploy
		repo, num, _ := issueRef(iss.URL)
		stubs[iss.URL] = fmt.Sprintf("%s:%d", repo, num)
	}
	p.Issues = issues
	return p, stubs
}

// printReady lists issues whose closing PRs are merged and deployed, the
// same lines `work sync` reports.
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
func statusStyle(s statusKind) *pterm.Style {
	switch s {
	case statusWorking:
		return pterm.NewStyle(pterm.FgGreen)
	case statusWaiting:
		return pterm.NewStyle(pterm.FgYellow)
	case statusClosed:
		return pterm.NewStyle(pterm.FgRed)
	}
	return pterm.NewStyle(pterm.FgWhite)
}

// printPlanStatus renders p to w: a status-colored title line,
// a bullet list of tasks (always open-colored — tasks in tasks[] are
// open by definition), and issue/PR sections with per-item colors and
// URLs on their own uncolored lines so they can be copied. Checklists
// follow each URL: deliverables, then change items, then deploy items. An
// issue listed in stubs is labelled with its stub, where its checklist
// lives.
func printPlanStatus(w io.Writer, p plan, stubs map[string]string) error {
	p = escapePlanText(p)
	st := statusStyle(p.Status)
	title := p.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintln(w, st.Sprintf("%s %s", statusIcon(p.Status), title))

	if len(p.Tasks) > 0 {
		openStyle := statusStyle(statusOpen)
		items := make([]pterm.BulletListItem, 0, len(p.Tasks))
		for _, t := range p.Tasks {
			line := strings.SplitN(strings.TrimSpace(t), "\n", 2)[0]
			if line == "" {
				continue
			}
			items = append(items, pterm.BulletListItem{
				Level:       0,
				Text:        line,
				TextStyle:   openStyle,
				BulletStyle: openStyle,
			})
		}
		if len(items) > 0 {
			list, err := pterm.DefaultBulletList.WithItems(items).Srender()
			if err != nil {
				return err
			}
			fmt.Fprint(w, list)
		}
	}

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
				fmt.Fprintf(w, "  %s %s\n", checkbox(d.Done), d.Text)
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
	return nil
}

// escapePlanText returns a copy of p with every printed text field
// passed through escapeUnsafe, since plans and GitHub supply them.
func escapePlanText(p plan) plan {
	p.Title = escapeUnsafe(p.Title)
	p.Tasks = slices.Clone(p.Tasks)
	for i := range p.Tasks {
		p.Tasks[i] = escapeUnsafe(p.Tasks[i])
	}
	issues := make([]Issue, len(p.Issues))
	for i, iss := range p.Issues {
		iss.Title, iss.URL = escapeUnsafe(iss.Title), escapeUnsafe(iss.URL)
		iss.Project.Status = escapeUnsafe(iss.Project.Status)
		ds := make([]deliverable, len(iss.Deliverable))
		for j, d := range iss.Deliverable {
			d.Text = escapeUnsafe(d.Text)
			ds[j] = d
		}
		iss.Deliverable = ds
		iss.Change, iss.Deploy = escapeItems(iss.Change), escapeItems(iss.Deploy)
		issues[i] = iss
	}
	p.Issues = issues
	prs := make([]PR, len(p.PRs))
	for i, pr := range p.PRs {
		pr.Title, pr.URL = escapeUnsafe(pr.Title), escapeUnsafe(pr.URL)
		pr.Mergeable, pr.State = escapeUnsafe(pr.Mergeable), escapeUnsafe(pr.State)
		pr.Change, pr.Deploy = escapeItems(pr.Change), escapeItems(pr.Deploy)
		prs[i] = pr
	}
	p.PRs = prs
	return p
}

func escapeItems(items []item) []item {
	out := make([]item, len(items))
	for i, it := range items {
		it.Action, it.Confirmation = escapeUnsafe(it.Action), escapeUnsafe(it.Confirmation)
		it.Jobs = slices.Clone(it.Jobs)
		for j := range it.Jobs {
			it.Jobs[j] = escapeUnsafe(it.Jobs[j])
		}
		out[i] = it
	}
	return out
}

// printItems renders change or deploy items as
// `[x] action  (confirm: …)  jobs: a, b`, omitting empty parts.
func printItems(w io.Writer, items []item) {
	for _, it := range items {
		line := checkbox(it.Done) + " " + it.Action
		if it.Confirmation != "" {
			line += "  (confirm: " + it.Confirmation + ")"
		}
		if len(it.Jobs) > 0 {
			line += "  jobs: " + strings.Join(it.Jobs, ", ")
		}
		fmt.Fprintf(w, "  %s\n", line)
	}
}

func checkbox(done bool) string {
	if done {
		return "[x]"
	}
	return "[ ]"
}

// issueStatusLabel prefers the project-board column when set, since
// that's the sprint status (e.g. "In Progress"). Falls back to a plain
// open/closed derived from the boolean.
func issueStatusLabel(iss Issue) string {
	if iss.Project.Status != "" {
		return iss.Project.Status
	}
	if iss.Closed {
		return "closed"
	}
	return "open"
}

// issueStatusKind maps an issue's project column (or closed flag) to
// one of our four statusKinds for coloring. Project columns are
// free-form on GitHub, so we match on common labels case-insensitively.
func issueStatusKind(iss Issue) statusKind {
	if iss.Closed {
		return statusClosed
	}
	switch strings.ToLower(iss.Project.Status) {
	case "in progress", "in review", "working":
		return statusWorking
	case "waiting", "blocked", "on hold":
		return statusWaiting
	case "done", "closed":
		return statusClosed
	}
	return statusOpen
}

// prStatusKind maps a PR's mergeable/state to one of our four
// statusKinds for coloring. mergeable wins when set; state is the
// fallback (MERGED/CLOSED → closed, else open).
func prStatusKind(pr PR) statusKind {
	switch strings.ToLower(pr.Mergeable) {
	case "clean", "mergeable":
		return statusWorking
	case "conflicting", "dirty":
		return statusWaiting
	case "draft":
		return statusOpen
	}
	switch strings.ToUpper(pr.State) {
	case "MERGED", "CLOSED":
		return statusClosed
	}
	return statusOpen
}
