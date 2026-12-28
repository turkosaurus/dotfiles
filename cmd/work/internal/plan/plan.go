package plan

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// PRByURL returns p's PR with url, or a zero PR when there is none.
func PRByURL(p Plan, url string) PR {
	i := slices.IndexFunc(p.PRs, func(pr PR) bool { return pr.URL == url })
	if url == "" || i < 0 {
		return PR{}
	}
	return p.PRs[i]
}

// HasPR reports whether p tracks any PR.
func HasPR(p Plan) bool {
	return slices.ContainsFunc(p.PRs, func(pr PR) bool { return pr.URL != "" })
}

// UpsertPR replaces the entry with matching URL in prs, or appends when no
// match. Used by sync to keep the branch's PR fresh without adding duplicates.
func UpsertPR(prs []PR, in PR) []PR {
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
func mergeComments(existing, fresh []Comment) []Comment {
	claimed := make([]bool, len(existing))
	out := make([]Comment, 0, len(fresh))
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
		e.Status = StatusClosed
		out = append(out, e)
	}
	return out
}

// commentHasLocalWork reports whether the user has authored anything on the
// comment worth preserving after its thread disappears upstream.
func commentHasLocalWork(c Comment) bool {
	return c.Title != "" || c.FixRef != "" || c.Plan != "" || c.Reply != ""
}

// compact drops entries from p's array fields that carry no meaningful
// data (blank URLs are the tell — they're stubs from seeded plans). Returns
// a copy — the caller's plan is not mutated. Applied at write time to keep
// meta.toml files free of `[[issue]] url = ”` clutter.
func compact(p Plan) Plan {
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

// Status is where a plan, or a review comment, stands.
type Status string

// Plan statuses, then the names and modes of a plan's files.
const (
	StatusOpen    Status = "open"
	StatusWaiting Status = "waiting"
	StatusWorking Status = "working"
	StatusClosed  Status = "closed"

	DirName                = ".work"
	MetaFile               = "meta.toml"
	ReviewFile             = "review.toml"
	LegacyFile             = "plan.toml"
	FileMode   os.FileMode = 0o644
	DirMode    os.FileMode = 0o755
)

// LegacyTaskDir is ~/w/t, where abandoned task files live. It is
// never listed or read.
const LegacyTaskDir = "t"

// Plan is one worktree or stub plan: .work/meta.toml plus the review
// comments kept in review.toml beside it.
type Plan struct {
	Title  string    `toml:"title" json:"title"`
	Status Status    `toml:"status" json:"status"`
	Due    time.Time `toml:"due,omitempty" json:"due,omitzero"`
	Slug   string    `toml:"slug,omitempty" json:"slug,omitempty"`
	// Repo is recorded on stubs only: where `work .` last branched.
	Repo   string  `toml:"repo,omitempty" json:"repo,omitempty"`
	Slack  Slack   `toml:"slack" json:"slack"`
	Issues []Issue `toml:"issue" json:"issue"`
	PRs    []PR    `toml:"pr" json:"pr"`
	Path   string  `toml:"path" json:"-"` // path to plan

	ModTime time.Time `toml:"-" json:"-"` // in-memory only: file mtime, used for age display
}

// Slack is the Slack thread a plan tracks.
type Slack struct {
	Title    string `toml:"title" json:"title"`
	URL      string `toml:"url" json:"url"`
	Body     string `toml:"body" multiline:"true" json:"body"`
	Waiting  bool   `toml:"waiting" json:"waiting"`
	Resolved bool   `toml:"resolved" json:"resolved"`
}

// Issue is a GitHub issue a plan tracks, with its checklist when the
// plan is the issue's stub.
type Issue struct {
	Title  string `toml:"title" json:"title"`
	URL    string `toml:"url" json:"url"`
	Closed bool   `toml:"closed" json:"closed"`
	// Reason is GitHub's stateReason for a closed issue, lowercased:
	// "completed", "not_planned" or "duplicate". Empty when open or unknown.
	Reason string `toml:"reason,omitempty" json:"reason,omitempty"`
	// Project records which board this issue was pulled from and its column
	// at the time of sync. Populated by sprint sync so future runs can
	// detect column moves without re-fetching the full board.
	Project IssueProject `toml:"project" json:"project"`

	Deliverable []Deliverable `toml:"deliverable,omitempty" json:"deliverable,omitempty"`
	Change      []Item        `toml:"change,omitempty" json:"change,omitempty"`
	Deploy      []Item        `toml:"deploy,omitempty" json:"deploy,omitempty"`
}

// IssueProject is the source board + column for an issue, when it came from
// a sprint sync. Omitted from output if URL is empty (compact drops
// zero-value issues; a bare project with no url stays inside a valid issue).
type IssueProject struct {
	URL    string `toml:"url" json:"url"`
	Status string `toml:"status" json:"status"`
}

// PR is a GitHub pull request a plan tracks.
type PR struct {
	Title     string `toml:"title" json:"title"`
	Mergeable string `toml:"mergeable" json:"mergeable"`
	URL       string `toml:"url" json:"url"`
	// State is the PR's lifecycle: OPEN / CLOSED / MERGED. Populated by
	// syncRoot from gh.PRForBranch. diffPlans watches transitions so merged
	// PRs surface as "pr: OPEN → MERGED" in the sync line.
	State    string    `toml:"state" json:"state"`
	Comments []Comment `toml:"comment,omitempty" json:"comment"`

	Change []Item `toml:"change,omitempty" json:"change,omitempty"`
	Deploy []Item `toml:"deploy,omitempty" json:"deploy,omitempty"`
}

// Item is one checklist entry: change work before merge, or deploy work
// after it. Jobs name .work/<job>.sh scripts that carry out the action.
type Item struct {
	Action       string   `toml:"action" json:"action"`
	Confirmation string   `toml:"confirmation" json:"confirmation"`
	Jobs         []string `toml:"jobs" json:"jobs"`
	Done         bool     `toml:"done" json:"done"`
}

// Deliverable is one thing an issue promises. Text is plain text, a PR URL,
// or `closes <PR URL>`; step 4 of the .work design interprets the forms.
type Deliverable struct {
	Text string `toml:"text" json:"text"`
	Done bool   `toml:"done" json:"done"`
}

// Comment is one incoming review comment and the local work on it.
type Comment struct {
	Title   string `toml:"title" json:"title"`
	Status  Status `toml:"status" json:"status"`
	Source  string `toml:"source" json:"source"`
	Author  string `toml:"author" json:"author"`
	Thread  string `toml:"thread" json:"thread"`
	FixRef  string `toml:"fix_ref" json:"fix_ref"`
	Comment string `toml:"comment" multiline:"true" json:"comment"`
	Plan    string `toml:"plan" multiline:"true" json:"plan"`
	Reply   string `toml:"reply" multiline:"true" json:"reply"`
}

// New returns an open plan titled title.
func New(title string) Plan {
	return Plan{
		Title:  title,
		Status: StatusOpen,
	}
}

// MetaPath returns the split-storage plan path for worktree dir.
func MetaPath(dir string) string {
	return filepath.Join(dir, DirName, MetaFile)
}

// PathFor returns the plan file for worktree or stub dir. A legacy
// plan.toml is never read; see IsUnmigrated.
func PathFor(dir string) string {
	return MetaPath(dir)
}

// WorkDir is ~/w, the root holding every worktree and stub. main sets
// it from config at startup; tests point it at a temp dir.
var WorkDir = filepath.Join(os.Getenv("HOME"), "w")

// Glob returns the .work/meta.toml of every worktree and stub under
// ~/w.
func Glob() ([]string, error) {
	metas, err := filepath.Glob(filepath.Join(WorkDir, "*", "*", DirName, MetaFile))
	if err != nil {
		return nil, fmt.Errorf("glob plans: %w", err)
	}
	return metas, nil
}

// ErrUnmigrated refuses a dir that still has only a legacy plan.toml.
var ErrUnmigrated = errors.New(
	"unmigrated: run cmd/work/scripts/migrate.sh from your dotfiles")

// IsUnmigrated reports whether dir has a legacy plan.toml and no
// .work/meta.toml. Such a dir is reported, never read or written.
func IsUnmigrated(dir string) bool {
	if _, err := os.Stat(MetaPath(dir)); !os.IsNotExist(err) {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, LegacyFile))
	return err == nil
}

// RemoveFiles deletes worktree dir's meta.toml and review.toml.
// Missing files are not an error.
func RemoveFiles(dir string) error {
	meta := MetaPath(dir)
	for _, p := range []string{meta, ReviewPath(meta)} {
		if err := removeUnder(dir, p); err != nil {
			return err
		}
	}
	return nil
}

// IsMetaPath reports whether p is a split-storage .work/meta.toml, whose
// review comments live in a sibling review.toml.
func IsMetaPath(p string) bool {
	return filepath.Base(p) == MetaFile &&
		filepath.Base(filepath.Dir(p)) == DirName
}

// ReviewPath returns the review.toml next to a meta.toml.
func ReviewPath(meta string) string {
	return filepath.Join(filepath.Dir(meta), ReviewFile)
}

// reviewData is the on-disk shape of .work/review.toml: incoming review
// comments keyed by PR URL, split from meta.toml so it stays short.
type reviewData struct {
	PRs []reviewPR `toml:"pr"`
}

type reviewPR struct {
	URL      string    `toml:"url"`
	Comments []Comment `toml:"comment"`
}

// fileError records which file a plan read failed on, since a
// meta.toml plan spans two files. Its message is the wrapped error's.
type fileError struct {
	path string
	err  error
}

func (e *fileError) Error() string { return e.err.Error() }
func (e *fileError) Unwrap() error { return e.err }

// FailedFile returns the file err names, or fallback when it names none.
func FailedFile(err error, fallback string) string {
	var fe *fileError
	if errors.As(err, &fe) {
		return fe.path
	}
	return fallback
}

// Read reads the plan at planPath, with the review comments from the
// review.toml beside a meta.toml.
func Read(planPath string) (Plan, error) {
	root, rel, err := OpenUnder(Dir(planPath), planPath)
	if err != nil {
		return Plan{}, &fileError{planPath, fmt.Errorf("read plan %q: %w", planPath, err)}
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(rel)
	if err != nil {
		return Plan{}, &fileError{planPath, fmt.Errorf("read plan %q: %w", planPath, err)}
	}
	var p Plan
	if err := toml.Unmarshal(data, &p); err != nil {
		return Plan{}, &fileError{planPath, fmt.Errorf("parse plan %q: %w", planPath, err)}
	}
	// The file's own actual location wins over any stored `path` field —
	// files can be moved, and the on-disk location is ground truth.
	p.Path = planPath
	if fi, err := root.Stat(rel); err == nil {
		p.ModTime = fi.ModTime()
	}
	if IsMetaPath(planPath) {
		if err := attachReview(&p, ReviewPath(planPath)); err != nil {
			return Plan{}, err
		}
	}
	return p, nil
}

// attachReview reads review.toml at reviewPath, when present, into p's
// PRs by URL. Comments for a URL absent from meta.toml get their own PR
// entry so a later write keeps them.
func attachReview(p *Plan, reviewPath string) error {
	data, err := ReadUnder(Dir(reviewPath), reviewPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return &fileError{reviewPath, fmt.Errorf("read review %q: %w", reviewPath, err)}
	}
	var rf reviewData
	if err := toml.Unmarshal(data, &rf); err != nil {
		return &fileError{reviewPath, fmt.Errorf("parse review %q: %w", reviewPath, err)}
	}
	for _, r := range rf.PRs {
		// compact drops blank-URL PRs, which would lose the comments.
		if r.URL == "" {
			return &fileError{reviewPath, fmt.Errorf("review.toml entry with empty url in %s", reviewPath)}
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

// relToWork returns p relative to WorkDir when p is under it, else p
// unchanged. Used at write-time to keep plan files portable — an absolute
// `$HOME/w/r/b/.work/meta.toml` becomes `r/b/.work/meta.toml`.
// There is no inverse helper: Read overrides `p.Path` from the file's
// on-disk location, so callers never see the stored relative form in memory.
func relToWork(p string) string {
	if rel, ok := Subpath(WorkDir, p); ok {
		return rel
	}
	return p
}

// Subpath returns p relative to root when p is root or lies beneath it.
// The result is "." when p is root itself.
// ok is false when root is empty or p is outside root.
func Subpath(root, p string) (rel string, ok bool) {
	if root == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return "", false
	}
	up := ".." + string(filepath.Separator)
	if rel == ".." || strings.HasPrefix(rel, up) {
		return "", false
	}
	return rel, true
}

// Write writes p to p.Path, splitting review comments into review.toml
// (removed when there are none).
func Write(p Plan) error {
	if p.Path == "" {
		return fmt.Errorf("write plan: empty path")
	}
	absPath := p.Path
	p = compact(p)
	var rf reviewData
	prs := make([]PR, len(p.PRs))
	for i, pr := range p.PRs {
		if len(pr.Comments) > 0 {
			rf.PRs = append(rf.PRs, reviewPR{URL: pr.URL, Comments: pr.Comments})
		}
		pr.Comments = nil
		prs[i] = pr
	}
	p.PRs = prs
	if err := writeFile(p, absPath); err != nil {
		return err
	}
	reviewPath := ReviewPath(absPath)
	if len(rf.PRs) == 0 {
		return removeUnder(Dir(absPath), reviewPath)
	}
	data, err := toml.Marshal(rf)
	if err != nil {
		return fmt.Errorf("marshal review: %w", err)
	}
	if err := WriteUnder(Dir(absPath), reviewPath, data); err != nil {
		return fmt.Errorf("write review %q: %w", reviewPath, err)
	}
	return nil
}

// writeFile marshals p into the single file at absPath.
func writeFile(p Plan, absPath string) error {
	// Store the plan's own path relative to ~/w so files are portable across
	// machines. Write to the absolute location, but marshal with the
	// relative form. In-memory callers keep the absolute p.Path — Read
	// resets it from the file's on-disk location.
	p.Path = relToWork(absPath)
	data, err := toml.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal plan: %w", err)
	}
	if err := WriteUnder(Dir(absPath), absPath, data); err != nil {
		return fmt.Errorf("write plan %q: %w", absPath, err)
	}
	return nil
}

// OpenUnder opens dir as an os.Root and returns path relative to it.
// Agents can write .work and plant symlinks there that the user's
// unsandboxed work would follow, so every .work access goes through the
// root, which refuses any path or link resolving outside dir. dir itself
// is trusted: agents cannot replace it, since its parent is not theirs.
func OpenUnder(dir, path string) (*os.Root, string, error) {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return nil, "", fmt.Errorf("open %s: %w", path, err)
	}
	if !filepath.IsLocal(rel) {
		return nil, "", fmt.Errorf("open %s: not under %s", path, dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", fmt.Errorf("open %s: %w", dir, err)
	}
	return root, rel, nil
}

// ReadUnder reads path, a file below dir; see OpenUnder.
func ReadUnder(dir, path string) ([]byte, error) {
	root, rel, err := OpenUnder(dir, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(rel)
}

// removeUnder removes path, a file below dir; see OpenUnder. A missing
// file is not an error.
func removeUnder(dir, path string) error {
	root, rel, err := OpenUnder(dir, path)
	if err != nil {
		return fmt.Errorf("remove %q: %w", path, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove %q: %w", path, err)
	}
	return nil
}

// WriteUnder writes data to path, a file below dir; see OpenUnder. The
// file is written to a temp file beside it and renamed into place, so
// readers never see a partial plan and a symlink at path is replaced
// rather than written through.
func WriteUnder(dir, path string, data []byte) (err error) {
	// A new stub's dir does not exist yet; dir is trusted either way.
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	root, rel, err := OpenUnder(dir, path)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(rel), DirMode); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	mode := FileMode
	if fi, err := root.Lstat(rel); err == nil && fi.Mode().IsRegular() {
		mode = fi.Mode().Perm()
	}
	// os.Root has no CreateTemp; O_EXCL on a random name stands in.
	tmp := filepath.Join(filepath.Dir(rel),
		"."+filepath.Base(rel)+"."+strconv.FormatUint(rand.Uint64(), 36))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp) // best effort; the write error matters
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		// The create mode is masked by umask; keep the old file's mode.
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := root.Rename(tmp, rel); err != nil {
		return fmt.Errorf("rename into %s: %w", path, err)
	}
	return nil
}
