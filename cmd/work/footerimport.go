package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// parsedFooter is a footer read back into checklist items, with the
// script each job's code block shows.
type parsedFooter struct {
	sections []footerSection
	scripts  map[string]string // job → script from its code block
}

var (
	// footnoteRef matches the `[^work-n]` mark ending an item.
	footnoteRef = regexp.MustCompile(`\[\^work-(\d+)\]$`)
	// footnoteDef matches a `[^work-n]: text` footnote line.
	footnoteDef = regexp.MustCompile(`^\[\^work-(\d+)\]: (.*)$`)
	// jobPlaceholder matches the line rendered for a job whose script
	// is missing or refused.
	jobPlaceholder = regexp.MustCompile(`^(?:missing|refused): \.work/(.+)\.sh$`)
)

// parseFooter reads a footer back into its sections: per item its text,
// done, confirmation (from its footnote), and jobs (from each code
// block's `# <job>` first line, or a missing: or refused: line). Closes
// lines and anything else outside an item are ignored.
func parseFooter(footer string) parsedFooter {
	out := parsedFooter{scripts: map[string]string{}}
	notes := map[string]string{}
	type at struct{ section, item int }
	refs := map[at]string{}
	var cur *footerSection
	var last *footerItem
	var fence, job string
	var script []string
	first := false
	for _, raw := range strings.Split(normalizeEOL(footer), "\n") {
		trimmed := strings.TrimSpace(raw)
		if fence != "" {
			switch {
			case trimmed == fence:
				if _, ok := out.scripts[job]; job != "" && !ok {
					out.scripts[job] = strings.Join(script, "\n") + "\n"
				}
				fence = ""
			case first:
				first = false
				if name, ok := strings.CutPrefix(trimmed, "# "); ok && last != nil {
					job = name
					last.jobs = append(last.jobs, job)
				}
			default:
				script = append(script, strings.TrimPrefix(raw, "  "))
			}
			continue
		}
		if run := backtickRun.FindString(trimmed); run != "" && strings.HasPrefix(trimmed, run) {
			fence, job, script, first = run, "", nil, true
			continue
		}
		if name, ok := strings.CutPrefix(raw, "### "); ok {
			out.sections = append(out.sections, footerSection{name: strings.TrimSpace(name)})
			cur, last = &out.sections[len(out.sections)-1], nil
			continue
		}
		if m := footnoteDef.FindStringSubmatch(raw); m != nil {
			notes[m[1]] = m[2]
			continue
		}
		if m := jobPlaceholder.FindStringSubmatch(trimmed); m != nil && last != nil {
			last.jobs = append(last.jobs, m[1])
			continue
		}
		m := footerLine.FindStringSubmatch(raw)
		if m == nil || cur == nil {
			continue
		}
		it := footerItem{text: m[2], done: m[1] != " "}
		ref := ""
		if r := footnoteRef.FindStringSubmatch(it.text); r != nil {
			it.text, ref = strings.TrimSuffix(it.text, r[0]), r[1]
		}
		cur.items = append(cur.items, it)
		last = &cur.items[len(cur.items)-1]
		if ref != "" {
			refs[at{len(out.sections) - 1, len(cur.items) - 1}] = ref
		}
	}
	for a, ref := range refs {
		out.sections[a.section].items[a.item].confirm = notes[ref]
	}
	return out
}

// applyIssue replaces iss's checklist with the parsed one. It refuses,
// changing nothing, a section an issue cannot hold or an item that
// could not be rendered back.
func (pf parsedFooter) applyIssue(iss *Issue) error {
	var next Issue
	for _, s := range pf.sections {
		switch s.name {
		case sectionDeliverables:
			for _, it := range s.items {
				if it.confirm != "" || len(it.jobs) > 0 {
					return fmt.Errorf("%s: %q has a confirmation or job", s.name, it.text)
				}
				next.Deliverable = append(next.Deliverable, deliverable{Text: it.text, Done: it.done})
			}
		case sectionChange:
			next.Change = append(next.Change, importItems(s.items)...)
		case sectionDeploy:
			next.Deploy = append(next.Deploy, importItems(s.items)...)
		default:
			return fmt.Errorf("section %q is not an issue checklist", s.name)
		}
	}
	if err := issueFooterError(next); err != nil {
		return err
	}
	if err := jobNamesError(next.Change, next.Deploy); err != nil {
		return err
	}
	iss.Deliverable, iss.Change, iss.Deploy = next.Deliverable, next.Change, next.Deploy
	return nil
}

// applyPR is applyIssue for a PR, which holds only Change and Deploy.
func (pf parsedFooter) applyPR(pr *PR) error {
	var next PR
	for _, s := range pf.sections {
		switch s.name {
		case sectionChange:
			next.Change = append(next.Change, importItems(s.items)...)
		case sectionDeploy:
			next.Deploy = append(next.Deploy, importItems(s.items)...)
		default:
			return fmt.Errorf("section %q is not a PR checklist", s.name)
		}
	}
	if err := prFooterError(next, nil); err != nil {
		return err
	}
	if err := jobNamesError(next.Change, next.Deploy); err != nil {
		return err
	}
	pr.Change, pr.Deploy = next.Change, next.Deploy
	return nil
}

func importItems(items []footerItem) []item {
	var out []item
	for _, it := range items {
		out = append(out, item{Action: it.text, Confirmation: it.confirm, Jobs: it.jobs, Done: it.done})
	}
	return out
}

// jobNamesError reports the first job name that is not valid.
func jobNamesError(lists ...[]item) error {
	for _, items := range lists {
		for _, it := range items {
			for _, job := range it.Jobs {
				if err := validJobName(job); err != nil {
					return fmt.Errorf("job %q: %w", job, err)
				}
			}
		}
	}
	return nil
}

// layout is the footer's structure as one comparable string: every
// item's section, text, confirmation, and jobs, but not its checked
// state, job scripts, or Closes lines.
func (pf parsedFooter) layout() string {
	var b strings.Builder
	for _, s := range pf.sections {
		for _, it := range s.items {
			fmt.Fprintf(&b, "%s\x00%s\x00%s\x00%s\n", s.name, it.text, it.confirm,
				strconv.Quote(strings.Join(it.jobs, "\x00")))
		}
	}
	return b.String()
}
