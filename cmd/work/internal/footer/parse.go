package footer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// Parsed is a footer read back into checklist items. stale marks
// a footer still holding the job lines or job scripts older versions
// rendered under items, so sync rewrites it without them.
type Parsed struct {
	sections []section
	stale    bool
}

var (
	// footnoteRef matches the `[^work-n]` mark ending an item.
	footnoteRef = regexp.MustCompile(`\[\^work-(\d+)\]$`)
	// footnoteDef matches a `[^work-n]: text` footnote line.
	footnoteDef = regexp.MustCompile(`^\[\^work-(\d+)\]: (.*)$`)
	// legacyJob matches the indented job line, or the opening fence of a
	// job script, that older versions rendered under an item. Script
	// lines are indented too, so they never parse as items.
	legacyJob = regexp.MustCompile("^\\s+(job: `work exec |```)")
)

// Parse reads a footer back into its sections: per item its text,
// done, and confirmation (from its footnote). Closes lines and anything
// else outside an item are ignored.
func Parse(footer string) Parsed {
	var out Parsed
	notes := map[string]string{}
	type at struct{ section, item int }
	refs := map[at]string{}
	var cur *section
	for _, raw := range strings.Split(NormalizeEOL(footer), "\n") {
		if name, ok := strings.CutPrefix(raw, "## "); ok {
			sec := section{name: strings.TrimSpace(name)}
			out.sections = append(out.sections, sec)
			cur = &out.sections[len(out.sections)-1]
			continue
		}
		if m := footnoteDef.FindStringSubmatch(raw); m != nil {
			notes[m[1]] = m[2]
			continue
		}
		if legacyJob.MatchString(raw) {
			out.stale = true
			continue
		}
		m := checkboxLine.FindStringSubmatch(raw)
		if m == nil || cur == nil {
			continue
		}
		it := item{text: m[2], done: m[1] != " "}
		ref := ""
		if r := footnoteRef.FindStringSubmatch(it.text); r != nil {
			it.text, ref = strings.TrimSuffix(it.text, r[0]), r[1]
		}
		cur.items = append(cur.items, it)
		if ref != "" {
			refs[at{len(out.sections) - 1, len(cur.items) - 1}] = ref
		}
	}
	for a, ref := range refs {
		out.sections[a.section].items[a.item].confirm = notes[ref]
	}
	return out
}

// Apply replaces c's checklist with the parsed one. Jobs are local, so
// each item keeps the jobs of the item with its section and text in c; a
// new item has none. It refuses, changing nothing, a section c cannot
// hold or an item that could not be rendered back.
func (pf Parsed) Apply(c Checklist) error {
	kind := "an issue"
	if c.deliverable == nil {
		kind = "a PR"
	}
	jobs := itemJobs(*c.change, *c.deploy)
	var dl []plan.Deliverable
	var change, deploy []plan.Item
	for _, s := range pf.sections {
		switch {
		case s.name == sectionDeliverables && c.deliverable != nil:
			for _, it := range s.items {
				if it.confirm != "" {
					return fmt.Errorf("%s: %q has a confirmation", s.name, it.text)
				}
				dl = append(dl, plan.Deliverable{Text: it.text, Done: it.done})
			}
		case s.name == sectionChanges:
			change = append(change, importItems(s, jobs)...)
		case s.name == sectionDeploy:
			deploy = append(deploy, importItems(s, jobs)...)
		default:
			return fmt.Errorf("section %q is not %s checklist", s.name, kind)
		}
	}
	next := Checklist{nil, &change, &deploy}
	if c.deliverable != nil {
		next.deliverable = &dl
	}
	// The caller reports the error with the URL it came from.
	if err := next.Check(nil); err != nil {
		return err
	}
	*c.change, *c.deploy = change, deploy
	if c.deliverable != nil {
		*c.deliverable = dl
	}
	return nil
}

// LostJob is a job link that Apply would drop: its item has no match by
// section and text in the parsed list. Item is the item's KeyLabel.
type LostJob struct {
	Job, Item string
}

// LostJobs lists, in c's order, each job link in c that Apply of pf
// would drop, because GitHub renamed or removed its item.
func (pf Parsed) LostJobs(c Checklist) []LostJob {
	kept := map[string]bool{}
	for _, k := range pf.keys() {
		kept[k] = true
	}
	var lost []LostJob
	for _, s := range []struct {
		name  string
		items []plan.Item
	}{{sectionChanges, *c.change}, {sectionDeploy, *c.deploy}} {
		for _, it := range s.items {
			k := checkKey(s.name, it.Action)
			if kept[k] {
				continue
			}
			for _, job := range it.Jobs {
				lost = append(lost, LostJob{Job: job, Item: KeyLabel(k)})
			}
		}
	}
	return lost
}

// itemJobs maps each change and deploy item's CheckState key to its jobs.
func itemJobs(change, deploy []plan.Item) map[string][]string {
	jobs := map[string][]string{}
	for _, it := range change {
		jobs[checkKey(sectionChanges, it.Action)] = it.Jobs
	}
	for _, it := range deploy {
		jobs[checkKey(sectionDeploy, it.Action)] = it.Jobs
	}
	return jobs
}

func importItems(s section, jobs map[string][]string) []plan.Item {
	var out []plan.Item
	for _, it := range s.items {
		out = append(out, plan.Item{
			Action:       it.text,
			Confirmation: it.confirm,
			Jobs:         jobs[checkKey(s.name, it.text)],
			Done:         it.done,
		})
	}
	return out
}

// checks returns the checked state of every item.
func (pf Parsed) checks() CheckState {
	cs := CheckState{}
	for _, s := range pf.sections {
		for _, it := range s.items {
			cs[checkKey(s.name, it.text)] = it.done
		}
	}
	return cs
}

// keys returns every item's key in order. Two footers with the same keys
// differ at most in confirmations and which boxes are checked.
func (pf Parsed) keys() []string {
	var keys []string
	for _, s := range pf.sections {
		for _, it := range s.items {
			keys = append(keys, checkKey(s.name, it.text))
		}
	}
	return keys
}

// layout is the footer's structure as one comparable string: every
// item's section, text, and confirmation, but not its checked state or
// Closes lines.
func (pf Parsed) layout() string {
	var b strings.Builder
	for _, s := range pf.sections {
		for _, it := range s.items {
			fmt.Fprintf(&b, "%s\x00%s\n", checkKey(s.name, it.text), it.confirm)
		}
	}
	return b.String()
}
