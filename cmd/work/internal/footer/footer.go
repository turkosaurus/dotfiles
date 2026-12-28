package footer

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// The footer is the block sync owns at the end of an issue or PR body.
// Everything outside these delimiters is never modified.
const (
	delimOpen  = plan.FooterOpen
	delimClose = plan.FooterClose
)

// Footer section headings, in render order. They are also the section
// half of a CheckState key.
const (
	sectionDeliverables = plan.SectionDeliverables
	sectionChanges      = plan.SectionChanges
	sectionDeploy       = plan.SectionDeploy
)

// ErrMalformed marks a body whose footer delimiters do not form
// exactly one block. Sync treats it as a conflict for that URL.
var ErrMalformed = errors.New("malformed footer")

// item is one checkbox line as rendered.
type item struct {
	text, confirm string
	done          bool
}

// section is one `## <name>` list.
type section struct {
	name  string
	items []item
}

// Checklist points at the checklist of one issue or PR entry, so the
// footer pass reads and changes either through one type. A PR has no
// deliverables.
type Checklist struct {
	deliverable    *[]plan.Deliverable // nil for a PR
	change, deploy *[]plan.Item
}

// IssueChecklist returns the checklist of iss.
func IssueChecklist(iss *plan.Issue) Checklist {
	return Checklist{&iss.Deliverable, &iss.Change, &iss.Deploy}
}

// PRChecklist returns the checklist of pr.
func PRChecklist(pr *plan.PR) Checklist {
	return Checklist{nil, &pr.Change, &pr.Deploy}
}

// sections returns the checklist as footer sections in render order.
func (c Checklist) sections() []section {
	var dl []item
	if c.deliverable != nil {
		for _, d := range *c.deliverable {
			dl = append(dl, item{text: d.Text, done: d.Done})
		}
	}
	return []section{
		{sectionDeliverables, dl},
		{sectionChanges, items(*c.change)},
		{sectionDeploy, items(*c.deploy)},
	}
}

// Len counts the checklist's items.
func (c Checklist) Len() int {
	n := len(*c.change) + len(*c.deploy)
	if c.deliverable != nil {
		n += len(*c.deliverable)
	}
	return n
}

// SetChecks sets done on every item whose key is in cs.
func (c Checklist) SetChecks(cs CheckState) {
	if c.deliverable != nil {
		for i, d := range *c.deliverable {
			if v, ok := cs[checkKey(sectionDeliverables, d.Text)]; ok {
				(*c.deliverable)[i].Done = v
			}
		}
	}
	setItemChecks(*c.change, sectionChanges, cs)
	setItemChecks(*c.deploy, sectionDeploy, cs)
}

func setItemChecks(items []plan.Item, section string, cs CheckState) {
	for i := range items {
		if v, ok := cs[checkKey(section, items[i].Action)]; ok {
			items[i].Done = v
		}
	}
}

// Render renders the checklist as a footer block, then one `Closes <ref>`
// line per entry in closes (`#4400`, or `owner/repo#4400` across repos).
// Returns "" when there is nothing to render.
func (c Checklist) Render(closes []string) string {
	return render(c.sections(), closes)
}

// renderIssue renders an issue's checklist as a footer block.
func renderIssue(iss plan.Issue) string {
	return IssueChecklist(&iss).Render(nil)
}

// renderPR renders a PR's checklist and its Closes lines.
func renderPR(pr plan.PR, closes []string) string {
	return PRChecklist(&pr).Render(closes)
}

func items(items []plan.Item) []item {
	out := make([]item, 0, len(items))
	for _, it := range items {
		out = append(out, item{
			text:    it.Action,
			confirm: it.Confirmation,
			done:    it.Done,
		})
	}
	return out
}

// render lays out the block: non-empty sections separated by blank
// lines, the Closes lines, then confirmations as footnotes numbered in
// render order. Jobs are personal and never rendered.
func render(sections []section, closes []string) string {
	var blocks [][]string
	var notes []string
	for _, s := range sections {
		if len(s.items) == 0 {
			continue
		}
		lines := []string{"## " + s.name}
		for _, it := range s.items {
			line := Checkbox(it.done) + " " + it.text
			if it.confirm != "" {
				notes = append(notes, it.confirm)
				line += fmt.Sprintf("[^work-%d]", len(notes))
			}
			lines = append(lines, "- "+line)
		}
		blocks = append(blocks, lines)
	}
	if len(closes) > 0 {
		var lines []string
		for _, ref := range closes {
			lines = append(lines, "Closes "+ref)
		}
		blocks = append(blocks, lines)
	}
	if len(blocks) == 0 {
		return ""
	}
	if len(notes) > 0 {
		var lines []string
		for i, n := range notes {
			lines = append(lines, fmt.Sprintf("[^work-%d]: %s", i+1, n))
		}
		blocks = append(blocks, lines)
	}
	out := []string{delimOpen}
	for i, b := range blocks {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, b...)
	}
	out = append(out, delimClose)
	return strings.Join(out, "\n")
}

// CheckSpliced is the last check before an update is queued: body
// with footer spliced in must hold exactly one well-formed footer block,
// equal to footer, or none when footer is "".
func CheckSpliced(body, footer string) error {
	spliced, err := Splice(body, footer)
	if err != nil {
		return fmt.Errorf("splice footer: %w", err)
	}
	got, found, err := Extract(spliced)
	switch {
	case err != nil:
		return fmt.Errorf("spliced body: %w", err)
	case footer == "" && !found:
		return nil
	case !found || got != NormalizeEOL(footer):
		return errors.New(
			"spliced body does not hold exactly the rendered footer")
	}
	return nil
}

// Extract returns the footer block in body, delimiters included,
// with CRLF line endings (as the GitHub web editor saves them) turned
// into LF. A body without delimiters has no footer. More than one opening
// or closing delimiter, a closing one before the opening one, or an
// opening one without a closing one is ErrMalformed.
func Extract(body string) (string, bool, error) {
	start, end, found, err := span(body)
	if err != nil || !found {
		return "", found, err
	}
	return NormalizeEOL(body[start:end]), true, nil
}

// NormalizeEOL turns CRLF line endings into LF.
func NormalizeEOL(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// span locates the footer block as body[start:end].
func span(body string) (start, end int, found bool, err error) {
	opens, closes := strings.Count(body, delimOpen), strings.Count(body, delimClose)
	if opens == 0 && closes == 0 {
		return 0, 0, false, nil
	}
	if opens != 1 || closes != 1 {
		return 0, 0, false, fmt.Errorf("%w: %d opening and %d closing delimiters",
			ErrMalformed, opens, closes)
	}
	start = strings.Index(body, delimOpen)
	end = strings.Index(body, delimClose)
	if end < start {
		return 0, 0, false, fmt.Errorf("%w: closing delimiter before opening", ErrMalformed)
	}
	return start, end + len(delimClose), true, nil
}

// Splice puts footer into body. An existing block is replaced; with
// none, footer is appended after a blank line (or becomes the body when it
// is empty). An empty footer removes the block and the blank lines before
// it. Text outside the block is left byte-identical.
func Splice(body, footer string) (string, error) {
	start, end, found, err := span(body)
	if err != nil {
		return "", err
	}
	switch {
	case found && footer != "":
		return body[:start] + footer + body[end:], nil
	case found:
		return strings.TrimRight(body[:start], "\r\n") + body[end:], nil
	case footer == "":
		return body, nil
	case body == "":
		return footer, nil
	}
	return body + "\n\n" + footer, nil
}

// CheckState maps checkKey(section, item text) (footnote marker
// stripped) to whether that box is checked.
type CheckState map[string]bool

// checkKey identifies an item by its section and text.
func checkKey(section, text string) string {
	return section + "\x00" + text
}

// checkboxLine matches a top-level checkbox line: `- [ ] text` or `- [x] text`.
var checkboxLine = regexp.MustCompile(`^- \[([ xX])\] (.*)$`)

// Check reports the first checklist text, or closes ref, that
// cannot be rendered safely, or two items with the same text in one
// section (they would share a CheckState key). The rules are
// plan.CheckItems and plan.CheckText.
func (c Checklist) Check(closes []string) error {
	var dl []plan.Deliverable
	if c.deliverable != nil {
		dl = *c.deliverable
	}
	if err := plan.CheckItems(dl, *c.change, *c.deploy); err != nil {
		return err
	}
	for _, ref := range closes {
		if err := plan.CheckText(ref); err != nil {
			return fmt.Errorf("closes ref: %w", err)
		}
	}
	return nil
}

// Checkbox renders done as a Markdown checkbox.
func Checkbox(done bool) string {
	if done {
		return "[x]"
	}
	return "[ ]"
}
