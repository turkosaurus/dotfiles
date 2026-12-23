package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// The footer is the block sync owns at the end of an issue or PR body.
// Everything outside these delimiters is never modified.
const (
	footerOpen  = "<!-- work:footer -->"
	footerClose = "<!-- /work:footer -->"
)

// Footer section headings, in render order. They are also the section
// half of a checkState key.
const (
	sectionDeliverables = "Deliverables"
	sectionChange       = "Change"
	sectionDeploy       = "Deploy"
)

// errMalformedFooter marks a body whose footer delimiters do not form
// exactly one block. Sync treats it as a conflict for that URL.
var errMalformedFooter = errors.New("malformed footer")

// footerItem is one checkbox line as rendered.
type footerItem struct {
	text, confirm string
	done          bool
	jobs          []string
}

// footerSection is one `### <name>` list.
type footerSection struct {
	name  string
	items []footerItem
}

// renderIssueFooter renders an issue's deliverables, change, and deploy
// items as a footer block, reading job scripts from dir/.work. Returns ""
// when the issue has nothing to render.
func renderIssueFooter(iss Issue, dir string) string {
	var dl []footerItem
	for _, d := range iss.Deliverable {
		dl = append(dl, footerItem{text: d.Text, done: d.Done})
	}
	return renderFooter([]footerSection{
		{sectionDeliverables, dl},
		{sectionChange, footerItems(iss.Change)},
		{sectionDeploy, footerItems(iss.Deploy)},
	}, nil, dir)
}

// renderPRFooter renders a PR's change and deploy items, then one
// `Closes <ref>` line per entry in closes (`#4400`, or `owner/repo#4400`
// across repos). Returns "" when there is nothing to render.
func renderPRFooter(pr PR, closes []string, dir string) string {
	return renderFooter([]footerSection{
		{sectionChange, footerItems(pr.Change)},
		{sectionDeploy, footerItems(pr.Deploy)},
	}, closes, dir)
}

func footerItems(items []item) []footerItem {
	out := make([]footerItem, 0, len(items))
	for _, it := range items {
		out = append(out, footerItem{
			text:    it.Action,
			confirm: it.Confirmation,
			done:    it.Done,
			jobs:    it.Jobs,
		})
	}
	return out
}

// renderFooter lays out the block: non-empty sections separated by blank
// lines, each job as an indented sh block under its item, the Closes
// lines, then confirmations as footnotes numbered in render order.
func renderFooter(sections []footerSection, closes []string, dir string) string {
	var blocks [][]string
	var notes []string
	for _, s := range sections {
		if len(s.items) == 0 {
			continue
		}
		lines := []string{"### " + s.name}
		for i, it := range s.items {
			line := checkbox(it.done) + " " + it.text
			if it.confirm != "" {
				notes = append(notes, it.confirm)
				line += fmt.Sprintf("[^work-%d]", len(notes))
			}
			lines = append(lines, "- "+line)
			for _, job := range it.jobs {
				lines = append(lines, "")
				lines = append(lines, jobBlock(dir, job)...)
			}
			// Keep a following item out of the last code block.
			if len(it.jobs) > 0 && i < len(s.items)-1 {
				lines = append(lines, "")
			}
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
	out := []string{footerOpen}
	for i, b := range blocks {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, b...)
	}
	out = append(out, footerClose)
	return strings.Join(out, "\n")
}

// backtickRun matches runs of backticks, to size a fence that no line of
// a job script can close early.
var backtickRun = regexp.MustCompile("`{3,}")

// jobBlock renders .work/<job>.sh from dir as a fenced sh block indented
// two spaces under its list item, headed by a `# <job>` comment. Empty
// lines stay empty. A missing script renders a visible missing: line,
// and one readJob refuses a refused: line (footerJobsError keeps such a
// footer from being pushed).
func jobBlock(dir, job string) []string {
	rel := filepath.Join(workDirName, job+".sh")
	data, err := readJob(dir, job)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{"  missing: " + rel}
	}
	if err != nil {
		return []string{"  refused: " + rel}
	}
	body := strings.TrimSuffix(string(data), "\n")
	fence := "```"
	for _, run := range backtickRun.FindAllString(body, -1) {
		if len(run) >= len(fence) {
			fence = strings.Repeat("`", len(run)+1)
		}
	}
	lines := []string{"  " + fence + "sh", "  # " + job}
	for _, l := range strings.Split(body, "\n") {
		if l == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, "  "+l)
	}
	return append(lines, "  "+fence)
}

// readJob reads dir/.work/<job>.sh for a footer. The name must be a
// valid job name, .work a real directory, and the script a regular file,
// never followed through a symlink, so a footer can only publish a file
// the user keeps in .work. A missing script is fs.ErrNotExist.
func readJob(dir, job string) ([]byte, error) {
	if err := validJobName(job); err != nil {
		return nil, err
	}
	work := filepath.Join(dir, workDirName)
	fi, err := os.Lstat(work)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", work)
	}
	p := filepath.Join(work, job+".sh")
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%s is a symlink", p)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return data, nil
}

// footerJobsError reports a job in items whose script exists but that
// readJob refuses to read, or that holds a footer delimiter, which would
// let the script reshape the footer around it.
func footerJobsError(dir string, lists ...[]item) error {
	for _, items := range lists {
		for _, it := range items {
			for _, job := range it.Jobs {
				data, err := readJob(dir, job)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return fmt.Errorf("job %q: %w", job, err)
				}
				if bytes.Contains(data, []byte(footerOpen)) || bytes.Contains(data, []byte(footerClose)) {
					return fmt.Errorf("job %q: script contains a footer delimiter", job)
				}
			}
		}
	}
	return nil
}

// splicedFooterError is the last check before an update is queued: body
// with footer spliced in must hold exactly one well-formed footer block,
// equal to footer, or none when footer is "".
func splicedFooterError(body, footer string) error {
	spliced, err := spliceFooter(body, footer)
	if err != nil {
		return err
	}
	got, found, err := extractFooter(spliced)
	switch {
	case err != nil:
		return fmt.Errorf("spliced body: %w", err)
	case footer == "" && !found:
		return nil
	case !found || got != normalizeEOL(footer):
		return errors.New("spliced body does not hold exactly the rendered footer")
	}
	return nil
}

// extractFooter returns the footer block in body, delimiters included,
// with CRLF line endings (as the GitHub web editor saves them) turned
// into LF. A body without delimiters has no footer. More than one opening
// or closing delimiter, a closing one before the opening one, an opening
// one without a closing one, or a code fence left open inside the block
// is errMalformedFooter.
func extractFooter(body string) (string, bool, error) {
	start, end, found, err := footerSpan(body)
	if err != nil || !found {
		return "", found, err
	}
	footer := normalizeEOL(body[start:end])
	if _, open := scanFooter(footer); open {
		return "", false, fmt.Errorf("%w: unterminated code fence", errMalformedFooter)
	}
	return footer, true, nil
}

// normalizeEOL turns CRLF line endings into LF.
func normalizeEOL(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// footerSpan locates the footer block as body[start:end].
func footerSpan(body string) (start, end int, found bool, err error) {
	opens, closes := strings.Count(body, footerOpen), strings.Count(body, footerClose)
	if opens == 0 && closes == 0 {
		return 0, 0, false, nil
	}
	if opens != 1 || closes != 1 {
		return 0, 0, false, fmt.Errorf("%w: %d opening and %d closing delimiters",
			errMalformedFooter, opens, closes)
	}
	start = strings.Index(body, footerOpen)
	end = strings.Index(body, footerClose)
	if end < start {
		return 0, 0, false, fmt.Errorf("%w: closing delimiter before opening", errMalformedFooter)
	}
	return start, end + len(footerClose), true, nil
}

// spliceFooter puts footer into body. An existing block is replaced; with
// none, footer is appended after a blank line (or becomes the body when it
// is empty). An empty footer removes the block and the blank lines before
// it. Text outside the block is left byte-identical.
func spliceFooter(body, footer string) (string, error) {
	start, end, found, err := footerSpan(body)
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

// checkState maps section + "\x00" + item text (footnote marker stripped)
// to whether that box is checked.
type checkState map[string]bool

// footerLine matches a top-level checkbox line: `- [ ] text` or `- [x] text`.
var footerLine = regexp.MustCompile(`^- \[([ xX])\] (.*)$`)

// footnoteMark matches the trailing `[^work-n]` footnote reference the
// renderer adds after an item with a confirmation.
var footnoteMark = regexp.MustCompile(`\[\^work-\d+\]$`)

// trailingMark matches any trailing footnote-style marker. Item text may
// not end in one, so a parsed item can never be confused with its marker.
var trailingMark = regexp.MustCompile(`\[\^[^\]]*\]$`)

// footerTextError reports why s cannot appear in a footer: footer text is
// one line, never contains a delimiter, and never ends in a [^...] marker.
func footerTextError(s string) error {
	switch {
	case strings.ContainsAny(s, "\r\n"):
		return fmt.Errorf("%q spans more than one line", s)
	case strings.Contains(s, footerOpen), strings.Contains(s, footerClose):
		return fmt.Errorf("%q contains a footer delimiter", s)
	case trailingMark.MatchString(s):
		return fmt.Errorf("%q ends in a [^...] footnote marker", s)
	}
	return nil
}

// issueFooterError reports the first issue text that cannot be rendered
// safely, or two items with the same text in one section (they would
// share a checkState key).
func issueFooterError(iss Issue) error {
	var texts []string
	for _, d := range iss.Deliverable {
		texts = append(texts, d.Text)
	}
	if err := sectionTextError(sectionDeliverables, texts); err != nil {
		return err
	}
	if err := itemsError(sectionChange, iss.Change); err != nil {
		return err
	}
	return itemsError(sectionDeploy, iss.Deploy)
}

// prFooterError is issueFooterError for a PR and its Closes refs.
func prFooterError(pr PR, closes []string) error {
	if err := itemsError(sectionChange, pr.Change); err != nil {
		return err
	}
	if err := itemsError(sectionDeploy, pr.Deploy); err != nil {
		return err
	}
	for _, ref := range closes {
		if err := footerTextError(ref); err != nil {
			return fmt.Errorf("closes ref: %w", err)
		}
	}
	return nil
}

func itemsError(section string, items []item) error {
	var texts []string
	for _, it := range items {
		texts = append(texts, it.Action)
		if err := footerTextError(it.Confirmation); err != nil {
			return fmt.Errorf("%s confirmation: %w", section, err)
		}
	}
	return sectionTextError(section, texts)
}

func sectionTextError(section string, texts []string) error {
	seen := map[string]bool{}
	for _, t := range texts {
		if err := footerTextError(t); err != nil {
			return fmt.Errorf("%s: %w", section, err)
		}
		if seen[t] {
			return fmt.Errorf("%s: %q listed twice", section, t)
		}
		seen[t] = true
	}
	return nil
}

// parseChecks reads the checked state of every item in a footer.
func parseChecks(footer string) checkState {
	cs := checkState{}
	for _, it := range footerEntries(footer) {
		cs[it.key] = it.done
	}
	return cs
}

// footerShape returns a footer's item keys in order. Two footers with the
// same shape differ at most in which boxes are checked.
func footerShape(footer string) []string {
	var keys []string
	for _, it := range footerEntries(footer) {
		keys = append(keys, it.key)
	}
	return keys
}

type footerEntry struct {
	key  string
	done bool
}

// footerEntries scans a footer for checkbox lines under a section heading,
// skipping fenced code so job scripts never count as items.
func footerEntries(footer string) []footerEntry {
	out, _ := scanFooter(footer)
	return out
}

// scanFooter is footerEntries that also reports a code fence still open
// at the end, which would hide every later item.
func scanFooter(footer string) ([]footerEntry, bool) {
	var out []footerEntry
	section, fence := "", ""
	for _, raw := range strings.Split(footer, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if trimmed == fence {
				fence = ""
			}
			continue
		}
		if run := backtickRun.FindString(trimmed); run != "" && strings.HasPrefix(trimmed, run) {
			fence = run
			continue
		}
		if name, ok := strings.CutPrefix(line, "### "); ok {
			section = strings.TrimSpace(name)
			continue
		}
		m := footerLine.FindStringSubmatch(line)
		if m == nil || section == "" {
			continue
		}
		text := footnoteMark.ReplaceAllString(m[2], "")
		out = append(out, footerEntry{
			key:  section + "\x00" + text,
			done: m[1] != " ",
		})
	}
	return out, fence != ""
}
