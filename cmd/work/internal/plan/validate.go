package plan

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// The footer delimiters bound the block sync owns at the end of an issue
// or PR body. No checklist text may contain them.
const (
	FooterOpen  = "<!-- work:footer -->"
	FooterClose = "<!-- /work:footer -->"
)

// Checklist section names, in render order. A footer renders each as a
// `## <name>` heading.
const (
	SectionDeliverables = "deliverables"
	SectionChanges      = "changes"
	SectionDeploy       = "deploy"
)

// trailingMark matches any trailing footnote-style marker. Item text may
// not end in one, so a parsed item can never be confused with its marker.
var trailingMark = regexp.MustCompile(`\[\^[^\]]*\]$`)

// CheckText reports why s cannot be checklist text: checklist text is
// one line, never contains a footer delimiter, and never ends in a [^...]
// marker.
func CheckText(s string) error {
	switch {
	case strings.ContainsAny(s, "\r\n"):
		return fmt.Errorf("%q spans more than one line", s)
	case strings.Contains(s, FooterOpen), strings.Contains(s, FooterClose):
		return fmt.Errorf("%q contains a footer delimiter", s)
	case trailingMark.MatchString(s):
		return fmt.Errorf("%q ends in a [^...] footnote marker", s)
	}
	return nil
}

// CheckItems reports the first checklist text that fails CheckText, or
// two items with the same text in one section (a footer could not tell
// their checkboxes apart). A PR has no deliverables.
func CheckItems(deliverable []Deliverable, change, deploy []Item) error {
	var dl []string
	for _, d := range deliverable {
		dl = append(dl, d.Text)
	}
	if err := checkSection(SectionDeliverables, dl, nil); err != nil {
		return err
	}
	for _, sec := range []struct {
		name  string
		items []Item
	}{{SectionChanges, change}, {SectionDeploy, deploy}} {
		var texts, confirms []string
		for _, it := range sec.items {
			texts = append(texts, it.Action)
			confirms = append(confirms, it.Confirmation)
		}
		if err := checkSection(sec.name, texts, confirms); err != nil {
			return err
		}
	}
	return nil
}

func checkSection(name string, texts, confirms []string) error {
	for _, c := range confirms {
		if err := CheckText(c); err != nil {
			return fmt.Errorf("%s confirmation: %w", name, err)
		}
	}
	seen := map[string]bool{}
	for _, s := range texts {
		if err := CheckText(s); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if seen[s] {
			return fmt.Errorf("%s: %q listed twice", name, s)
		}
		seen[s] = true
	}
	return nil
}

// jobNameRe is the only job-name shape accepted: it cannot escape .work,
// hide as a dotfile, read as a flag, or carry markup or whitespace into
// a footer.
var jobNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidJobName rejects any job name jobNameRe does not match.
func ValidJobName(job string) error {
	if !jobNameRe.MatchString(job) {
		return fmt.Errorf("invalid job name %q: want %s", job, jobNameRe)
	}
	return nil
}

// ValidRepo rejects a repo name that is not a plain dir name: a repo
// names a dir under WorkDir and the repos dir, so it must not climb out.
func ValidRepo(repo string) error {
	if !repoNameRe.MatchString(repo) || repo == "." || repo == ".." {
		return fmt.Errorf("invalid repo %q: want a plain dir name", repo)
	}
	return nil
}

// Validate rejects plans that Write would store lossily or that other
// commands cannot read back, and issue checklists in dir when dir is not
// that issue's stub.
func Validate(dir string, p Plan) error {
	if p.Repo != "" {
		if err := ValidRepo(p.Repo); err != nil {
			return err
		}
	}
	switch p.Status {
	case StatusOpen, StatusWaiting, StatusWorking, StatusClosed:
	default:
		return fmt.Errorf("status %q: want open, waiting, working, or closed", p.Status)
	}
	for i, iss := range p.Issues {
		if iss.URL == "" {
			return fmt.Errorf("issue[%d].url is empty", i)
		}
		if err := checkURL(iss.URL); err != nil {
			return fmt.Errorf("issue[%d].url: %w", i, err)
		}
		for j, d := range iss.Deliverable {
			if d.Text == "" {
				return fmt.Errorf("issue[%d].deliverable[%d].text is empty", i, j)
			}
		}
		if err := validateItems(fmt.Sprintf("issue[%d]", i), iss.Change, iss.Deploy); err != nil {
			return err
		}
		if err := CheckItems(iss.Deliverable, iss.Change, iss.Deploy); err != nil {
			return fmt.Errorf("issue[%d]: %w", i, err)
		}
		if err := CheckHome(dir, iss); err != nil {
			return err
		}
	}
	for i, pr := range p.PRs {
		if pr.URL == "" {
			return fmt.Errorf("pr[%d].url is empty", i)
		}
		if err := checkURL(pr.URL); err != nil {
			return fmt.Errorf("pr[%d].url: %w", i, err)
		}
		if err := validateItems(fmt.Sprintf("pr[%d]", i), pr.Change, pr.Deploy); err != nil {
			return err
		}
		if err := CheckItems(nil, pr.Change, pr.Deploy); err != nil {
			return fmt.Errorf("pr[%d]: %w", i, err)
		}
		for j, c := range pr.Comments {
			if !slices.Contains(commentStatuses, c.Status) {
				return fmt.Errorf("pr[%d].comment[%d].status %q: want empty, open, pending, done, or closed",
					i, j, c.Status)
			}
		}
	}
	return nil
}

// commentStatuses are the review-comment states /pr-review writes.
var commentStatuses = []Status{"", "open", "pending", "done", "closed"}

// KeepComments stops a put from dropping review comments by omission. A
// PR whose comment key is absent (or null) keeps its comments from old,
// by URL; an explicit array, even empty, is used as given. Removing a PR
// that still has comments is refused.
func KeepComments(old Plan, p *Plan) error {
	byURL := map[string][]Comment{}
	for _, pr := range old.PRs {
		if len(pr.Comments) > 0 {
			byURL[pr.URL] = pr.Comments
		}
	}
	kept := map[string]bool{}
	for i := range p.PRs {
		pr := &p.PRs[i]
		kept[pr.URL] = true
		if pr.Comments == nil {
			pr.Comments = byURL[pr.URL]
		}
	}
	for _, pr := range old.PRs {
		if len(pr.Comments) > 0 && !kept[pr.URL] {
			return fmt.Errorf("pr %s has review comments; keep it in the payload", pr.URL)
		}
	}
	return nil
}

func validateItems(prefix string, change, deploy []Item) error {
	lists := []struct {
		name  string
		items []Item
	}{{"change", change}, {"deploy", deploy}}
	for _, l := range lists {
		for i, it := range l.items {
			if it.Action == "" {
				return fmt.Errorf("%s.%s[%d].action is empty", prefix, l.name, i)
			}
			for j, name := range it.Jobs {
				if err := ValidJobName(name); err != nil {
					return fmt.Errorf("%s.%s[%d].jobs[%d]: %w", prefix, l.name, i, j, err)
				}
			}
		}
	}
	return nil
}

// checkURL refuses a URL carrying characters that could rewrite the
// terminal when it is printed. URLs can arrive from agents via meta put,
// and every printer would otherwise have to remember to escape them.
func checkURL(u string) error {
	bad := func(r rune) bool { return unicode.IsSpace(r) || tty.UnsafeRune(r) }
	if !utf8.ValidString(u) || strings.ContainsFunc(u, bad) {
		return fmt.Errorf("%q contains whitespace or a control or invisible character", u)
	}
	return nil
}
