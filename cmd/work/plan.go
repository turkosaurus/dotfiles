package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// legacyPRHeader matches `[pr]` on its own line — the old single-table shape.
// upgradeLegacyPR rewrites it to `[[pr]]` so the field can unmarshal as []PR.
// Guard: if the file already contains `[[pr]]`, migration is skipped; this
// avoids rewriting `[pr]` occurrences inside multi-line string literals like
// `tasks[]` blocks.
var legacyPRHeader = regexp.MustCompile(`(?m)^\[pr\]$`)

func upgradeLegacyPR(data []byte) []byte {
	if bytes.Contains(data, []byte("[[pr]]")) {
		return data
	}
	return legacyPRHeader.ReplaceAll(data, []byte("[[pr]]"))
}

// firstPR returns the first PR in a plan, or a zero PR if none.
// Convenience for sites that used to read the singular p.PR field.
func firstPR(p plan) PR {
	if len(p.PRs) == 0 {
		return PR{}
	}
	return p.PRs[0]
}

// upsertPR replaces the entry with matching URL in prs, or appends when no
// match. Used by sync to keep the branch's PR fresh without adding duplicates.
func upsertPR(prs []PR, in PR) []PR {
	for i, existing := range prs {
		if existing.URL == in.URL {
			in.Comments = mergeComments(existing.Comments, in.Comments)
			// Checklists live only locally; a fetch never carries them.
			in.Change, in.Deploy = existing.Change, existing.Deploy
			prs[i] = in
			return prs
		}
	}
	return append(prs, in)
}

// mergeComments folds a freshly fetched comment list into the existing one
// so locally authored fields survive a resync. Fetched entries carry only
// upstream truth (body, source, author); status, title, fix_ref, plan, and
// reply live solely in the plan file. Matching is by thread ID then author,
// in order of appearance (a thread can hold several comments). Existing
// entries whose thread no longer appears upstream (resolved or deleted) are
// kept at the end — flipped to closed — when they hold local work; bare
// ones are dropped.
func mergeComments(existing, fresh []comment) []comment {
	claimed := make([]bool, len(existing))
	out := make([]comment, 0, len(fresh))
	for _, f := range fresh {
		for i, e := range existing {
			if claimed[i] || e.Thread != f.Thread || e.Author != f.Author {
				continue
			}
			claimed[i] = true
			if e.Status != "" {
				f.Status = e.Status
			}
			f.Title = e.Title
			f.FixRef = e.FixRef
			f.Plan = e.Plan
			f.Reply = e.Reply
			break
		}
		out = append(out, f)
	}
	for i, e := range existing {
		if claimed[i] || !commentHasLocalWork(e) {
			continue
		}
		e.Status = statusClosed
		out = append(out, e)
	}
	return out
}

// commentHasLocalWork reports whether the user has authored anything on the
// comment worth preserving after its thread disappears upstream.
func commentHasLocalWork(c comment) bool {
	return c.Title != "" || c.FixRef != "" || c.Plan != "" || c.Reply != ""
}

// compactPlan drops entries from p's array fields that carry no meaningful
// data (blank URLs are the tell — they're stubs from seeded plans). Returns
// a copy — the caller's plan is not mutated. Applied at write time to keep
// plan.toml files free of `[[issue]] url = ''` clutter.
func compactPlan(p plan) plan {
	issues := p.Issues[:0:0]
	for _, i := range p.Issues {
		if i.URL != "" {
			issues = append(issues, i)
		}
	}
	prs := p.PRs[:0:0]
	for _, pr := range p.PRs {
		if pr.URL != "" {
			prs = append(prs, pr)
		}
	}
	p.Issues = issues
	p.PRs = prs
	return p
}

type statusKind string

const (
	statusOpen    statusKind = "open"
	statusWaiting statusKind = "waiting"
	statusWorking statusKind = "working"
	statusClosed  statusKind = "closed"

	workDirName                    = ".work"
	metaFileName                   = "meta.toml"
	reviewFileName                 = "review.toml"
	legacyPlanFileName             = "plan.toml"
	// legacyTaskDirName is ~/w/t, where abandoned task files live. It is
	// never listed or read.
	legacyTaskDirName = "t"
	planFileMode       os.FileMode = 0o644
	workDirMode        os.FileMode = 0o755
)

type plan struct {
	Title  string     `toml:"title" json:"title"`
	Status statusKind `toml:"status" json:"status"`
	Due    time.Time  `toml:"due,omitempty" json:"due,omitzero"`
	Slug   string     `toml:"slug,omitempty" json:"slug,omitempty"`
	// Repo is recorded on stubs only: where `work .` last branched.
	Repo   string   `toml:"repo,omitempty" json:"repo,omitempty"`
	Tasks  []string `toml:"tasks" json:"tasks"`
	Slack  slack    `toml:"slack" json:"slack"`
	Issues []Issue  `toml:"issue" json:"issue"`
	PRs    []PR     `toml:"pr" json:"pr"`
	Path   string   `toml:"path" json:"-"` // path to plan

	broken bool      `toml:"-"` // in-memory only: true if this plan couldn't be parsed
	mtime  time.Time `toml:"-"` // in-memory only: file mtime, used for age display
}

type slack struct {
	Title    string `toml:"title" json:"title"`
	URL      string `toml:"url" json:"url"`
	Body     string `toml:"body" multiline:"true" json:"body"`
	Waiting  bool   `toml:"waiting" json:"waiting"`
	Resolved bool   `toml:"resolved" json:"resolved"`
}

type Issue struct {
	Title  string `toml:"title" json:"title"`
	URL    string `toml:"url" json:"url"`
	Closed bool   `toml:"closed" json:"closed"`
	// Project records which board this issue was pulled from and its column
	// at the time of sync. Populated by sprint sync so future runs can
	// detect column moves without re-fetching the full board.
	Project IssueProject `toml:"project" json:"project"`

	Deliverable []deliverable `toml:"deliverable,omitempty" json:"deliverable,omitempty"`
	Change      []item        `toml:"change,omitempty" json:"change,omitempty"`
	Deploy      []item        `toml:"deploy,omitempty" json:"deploy,omitempty"`
}

// IssueProject is the source board + column for an issue, when it came from
// a sprint sync. Omitted from output if URL is empty (compactPlan drops
// zero-value issues; a bare project with no url stays inside a valid issue).
type IssueProject struct {
	URL    string `toml:"url" json:"url"`
	Status string `toml:"status" json:"status"`
}

type PR struct {
	Title     string `toml:"title" json:"title"`
	Mergeable string `toml:"mergeable" json:"mergeable"`
	URL       string `toml:"url" json:"url"`
	// State is the PR's lifecycle: OPEN / CLOSED / MERGED. Populated by
	// syncRoot from prForBranch. diffPlans watches transitions so merged
	// PRs surface as "pr: OPEN → MERGED" in the sync line.
	State    string    `toml:"state" json:"state"`
	Comments []comment `toml:"comment,omitempty" json:"comment"`

	Change []item `toml:"change,omitempty" json:"change,omitempty"`
	Deploy []item `toml:"deploy,omitempty" json:"deploy,omitempty"`
}

// item is one checklist entry: change work before merge, or deploy work
// after it. Jobs name .work/<job>.sh scripts that carry out the action.
type item struct {
	Action       string   `toml:"action" json:"action"`
	Confirmation string   `toml:"confirmation" json:"confirmation"`
	Jobs         []string `toml:"jobs" json:"jobs"`
	Done         bool     `toml:"done" json:"done"`
}

// deliverable is one thing an issue promises. Text is plain text, a PR URL,
// or `closes <PR URL>`; step 4 of the .work design interprets the forms.
type deliverable struct {
	Text string `toml:"text" json:"text"`
	Done bool   `toml:"done" json:"done"`
}

type comment struct {
	Title   string     `toml:"title" json:"title"`
	Status  statusKind `toml:"status" json:"status"`
	Source  string     `toml:"source" json:"source"`
	Author  string     `toml:"author" json:"author"`
	Thread  string     `toml:"thread" json:"thread"`
	FixRef  string     `toml:"fix_ref" json:"fix_ref"`
	Comment string     `toml:"comment" multiline:"true" json:"comment"`
	Plan    string     `toml:"plan" multiline:"true" json:"plan"`
	Reply   string     `toml:"reply" multiline:"true" json:"reply"`
}

func defaultPlan(title string) plan {
	return plan{
		Title:  title,
		Status: statusOpen,
	}
}

// metaPath returns the split-storage plan path for worktree dir.
func metaPath(dir string) string {
	return filepath.Join(dir, workDirName, metaFileName)
}

// planPathFor returns the plan file for worktree or stub dir. A legacy
// plan.toml is never read; see isUnmigrated.
func planPathFor(dir string) string {
	return metaPath(dir)
}

// planGlob returns the .work/meta.toml of every worktree and stub under
// ~/w.
func planGlob() ([]string, error) {
	metas, err := filepath.Glob(filepath.Join(defaultWorkDir, "*", "*", workDirName, metaFileName))
	if err != nil {
		return nil, fmt.Errorf("glob plans: %w", err)
	}
	return metas, nil
}

// errUnmigrated refuses a dir that still has only a legacy plan.toml.
var errUnmigrated = errors.New("unmigrated: run the one-shot migrate")

// isUnmigrated reports whether dir has a legacy plan.toml and no
// .work/meta.toml. Such a dir is reported, never read or written.
func isUnmigrated(dir string) bool {
	if _, err := os.Stat(metaPath(dir)); !os.IsNotExist(err) {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, legacyPlanFileName))
	return err == nil
}

// removePlanFiles deletes worktree dir's meta.toml and review.toml.
// Missing files are not an error.
func removePlanFiles(dir string) error {
	meta := metaPath(dir)
	for _, p := range []string{meta, reviewPathFor(meta)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %q: %w", p, err)
		}
	}
	return nil
}

// isMetaPath reports whether p is a split-storage .work/meta.toml, whose
// review comments live in a sibling review.toml.
func isMetaPath(p string) bool {
	return filepath.Base(p) == metaFileName &&
		filepath.Base(filepath.Dir(p)) == workDirName
}

// reviewPathFor returns the review.toml next to a meta.toml.
func reviewPathFor(meta string) string {
	return filepath.Join(filepath.Dir(meta), reviewFileName)
}

// reviewFile is the on-disk shape of .work/review.toml: incoming review
// comments keyed by PR URL, split from meta.toml so it stays short.
type reviewFile struct {
	PRs []reviewPR `toml:"pr"`
}

type reviewPR struct {
	URL      string    `toml:"url"`
	Comments []comment `toml:"comment"`
}

// planFileError records which file a plan read failed on, since a
// meta.toml plan spans two files. Its message is the wrapped error's.
type planFileError struct {
	path string
	err  error
}

func (e *planFileError) Error() string { return e.err.Error() }
func (e *planFileError) Unwrap() error { return e.err }

// failedPlanFile returns the file err names, or fallback when it names none.
func failedPlanFile(err error, fallback string) string {
	var fe *planFileError
	if errors.As(err, &fe) {
		return fe.path
	}
	return fallback
}

func readPlan(planPath string) (plan, error) {
	data, err := os.ReadFile(planPath)
	if err != nil {
		return plan{}, &planFileError{planPath, fmt.Errorf("read plan %q: %w", planPath, err)}
	}
	data = upgradeLegacyPR(data)
	var p plan
	if err := toml.Unmarshal(data, &p); err != nil {
		return plan{}, &planFileError{planPath, fmt.Errorf("parse plan %q: %w", planPath, err)}
	}
	// The file's own actual location wins over any stored `path` field —
	// files can be moved, and the on-disk location is ground truth.
	p.Path = planPath
	if fi, err := os.Stat(planPath); err == nil {
		p.mtime = fi.ModTime()
	}
	if isMetaPath(planPath) {
		if err := attachReview(&p, reviewPathFor(planPath)); err != nil {
			return plan{}, err
		}
	}
	return p, nil
}

// attachReview reads review.toml at reviewPath, when present, into p's
// PRs by URL. Comments for a URL absent from meta.toml get their own PR
// entry so a later write keeps them.
func attachReview(p *plan, reviewPath string) error {
	data, err := os.ReadFile(reviewPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return &planFileError{reviewPath, fmt.Errorf("read review %q: %w", reviewPath, err)}
	}
	var rf reviewFile
	if err := toml.Unmarshal(data, &rf); err != nil {
		return &planFileError{reviewPath, fmt.Errorf("parse review %q: %w", reviewPath, err)}
	}
	for _, r := range rf.PRs {
		// compactPlan drops blank-URL PRs, which would lose the comments.
		if r.URL == "" {
			return &planFileError{reviewPath, fmt.Errorf("review.toml entry with empty url in %s", reviewPath)}
		}
		i := slices.IndexFunc(p.PRs, func(pr PR) bool { return pr.URL == r.URL })
		if i < 0 {
			p.PRs = append(p.PRs, PR{URL: r.URL, Comments: r.Comments})
			continue
		}
		p.PRs[i].Comments = append(p.PRs[i].Comments, r.Comments...)
	}
	return nil
}

// relToWork returns p relative to defaultWorkDir when p is under it, else p
// unchanged. Used at write-time to keep plan files portable — an absolute
// `$HOME/w/t/1.toml` becomes `t/1.toml`. There is no inverse
// helper: readPlan overrides `p.Path` from the file's on-disk location, so
// callers never see the stored relative form in memory.
func relToWork(p string) string {
	if defaultWorkDir == "" {
		return p
	}
	prefix := defaultWorkDir + "/"
	if p == defaultWorkDir {
		return "."
	}
	if len(p) > len(prefix) && p[:len(prefix)] == prefix {
		return p[len(prefix):]
	}
	return p
}

func writePlan(p plan) error {
	if p.Path == "" {
		return fmt.Errorf("write plan: empty path")
	}
	absPath := p.Path
	p = compactPlan(p)
	if !isMetaPath(absPath) {
		return writePlanFile(p, absPath)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), workDirMode); err != nil {
		return fmt.Errorf("create %q: %w", filepath.Dir(absPath), err)
	}
	var rf reviewFile
	prs := make([]PR, len(p.PRs))
	for i, pr := range p.PRs {
		if len(pr.Comments) > 0 {
			rf.PRs = append(rf.PRs, reviewPR{URL: pr.URL, Comments: pr.Comments})
		}
		pr.Comments = nil
		prs[i] = pr
	}
	p.PRs = prs
	if err := writePlanFile(p, absPath); err != nil {
		return err
	}
	reviewPath := reviewPathFor(absPath)
	if len(rf.PRs) == 0 {
		if err := os.Remove(reviewPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove review %q: %w", reviewPath, err)
		}
		return nil
	}
	data, err := toml.Marshal(rf)
	if err != nil {
		return fmt.Errorf("marshal review: %w", err)
	}
	if err := os.WriteFile(reviewPath, data, planFileMode); err != nil {
		return fmt.Errorf("write review %q: %w", reviewPath, err)
	}
	return nil
}

// writePlanFile marshals p into the single file at absPath.
func writePlanFile(p plan, absPath string) error {
	// Store the plan's own path relative to ~/w so files are portable across
	// machines. Write to the absolute location, but marshal with the
	// relative form. In-memory callers keep the absolute p.Path — readPlan
	// resets it from the file's on-disk location.
	p.Path = relToWork(absPath)
	data, err := toml.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal plan: %w", err)
	}
	data = literalTasks(data)
	if err := os.WriteFile(absPath, data, planFileMode); err != nil {
		return fmt.Errorf("write plan %q: %w", absPath, err)
	}
	return nil
}

// literalTasks rewrites the top-level tasks array in marshalled plan data so
// that multi-line tasks are TOML multi-line literal strings, readable and
// diffable, instead of one line of \n escapes:
//
//	tasks = [
//	    'one line',
//	    '''
//	first line
//	second line
//	''',
//	]
//
// The content is written verbatim, so the closing quotes sit on their own
// line exactly when the task ends with a newline. Tasks containing three
// single quotes or control characters other than newline and tab keep
// go-toml's escaped form. The result must unmarshal to the same plan as
// data; otherwise data is returned unchanged.
func literalTasks(data []byte) []byte {
	var orig plan
	if err := toml.Unmarshal(data, &orig); err != nil {
		return data
	}
	if !slices.ContainsFunc(orig.Tasks, literalOK) {
		return data
	}
	lines := strings.SplitAfter(string(data), "\n")
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "[") {
			break // tables start: tasks is a top-level key before them
		}
		if strings.HasPrefix(l, "tasks = [") {
			at = i
			break
		}
	}
	if at < 0 {
		return data
	}
	var b strings.Builder
	b.WriteString("tasks = [\n")
	for _, t := range orig.Tasks {
		if literalOK(t) {
			b.WriteString("    '''\n" + t + "''',\n")
			continue
		}
		enc, err := toml.Marshal(struct {
			V string `toml:"v"`
		}{t})
		if err != nil {
			return data
		}
		b.WriteString("    " + strings.TrimSuffix(strings.TrimPrefix(string(enc), "v = "), "\n") + ",\n")
	}
	b.WriteString("]\n")
	lines[at] = b.String()
	out := []byte(strings.Join(lines, ""))
	var back plan
	if err := toml.Unmarshal(out, &back); err != nil || !reflect.DeepEqual(back, orig) {
		return data
	}
	return out
}

// literalOK reports whether task t should be, and can be, written as a
// multi-line literal string.
func literalOK(t string) bool {
	if !strings.Contains(t, "\n") || strings.Contains(t, "'''") {
		return false
	}
	for _, r := range t {
		if r != '\n' && r != '\t' && (r < 0x20 || r == 0x7f) {
			return false
		}
	}
	return true
}
