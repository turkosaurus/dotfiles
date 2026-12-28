package plan

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A plan lives in one of two homes under WorkDir: a git worktree
// ~/w/<repo>/<branch>, or an issue stub ~/w/<repo>/<num>, which has no
// git. An issue's checklist (deliverables, and issue-level change and
// deploy items) lives only in its stub. Every other plan holding the
// issue keeps its url, title, closed flag, and project stamp, and
// nothing else.

// HasChecklist reports whether iss carries any checklist content.
func (iss Issue) HasChecklist() bool {
	return len(iss.Deliverable) > 0 || len(iss.Change) > 0 || len(iss.Deploy) > 0
}

// Bare returns iss without its checklist.
func (iss Issue) Bare() Issue {
	iss.Deliverable, iss.Change, iss.Deploy = nil, nil, nil
	return iss
}

// repoNameRe is the shape of a GitHub repo name, which names a dir
// under WorkDir.
var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// IssueRef parses a GitHub issue URL into its repo and number. PR and
// other URLs are rejected, as is a repo that is not a plain dir name,
// since issue URLs can come from agents and the repo names a stub dir.
func IssueRef(rawURL string) (repo string, num int, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, fmt.Errorf("parse url %q: %w", rawURL, err)
	}
	if u.Scheme != "https" || u.Host != "github.com" {
		return "", 0, fmt.Errorf("not a github.com issue url: %q", rawURL)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "issues" {
		return "", 0, fmt.Errorf("not an issue url: %q", rawURL)
	}
	repo = parts[1]
	if err := ValidRepo(repo); err != nil {
		return "", 0, fmt.Errorf("%q: %w", rawURL, err)
	}
	num, err = strconv.Atoi(parts[3])
	if err != nil {
		return "", 0, fmt.Errorf("bad issue number in %q: %w", rawURL, err)
	}
	if num <= 0 {
		return "", 0, fmt.Errorf("bad issue number in %q: want > 0", rawURL)
	}
	return repo, num, nil
}

// StubDir returns ~/w/<repo>/<num> for an issue URL.
func StubDir(issueURL string) (string, error) {
	repo, num, err := IssueRef(issueURL)
	if err != nil {
		return "", fmt.Errorf("stub dir: %w", err)
	}
	return stubPath(repo, strconv.Itoa(num))
}

// stubPath returns ~/w/<repo>/<name>, refusing any path that is not
// exactly two levels below WorkDir.
func stubPath(repo, name string) (string, error) {
	dir := path.Join(WorkDir, repo, name)
	rel, err := filepath.Rel(WorkDir, dir)
	if err != nil || !filepath.IsLocal(rel) ||
		len(strings.Split(rel, string(filepath.Separator))) != 2 {
		return "", fmt.Errorf("stub dir %s: not two levels under %s", dir, WorkDir)
	}
	return dir, nil
}

// writeStub writes a new stub's plan. Tests swap it to force a failed
// write.
var writeStub = Write

// NewStub creates the stub directory for iss and writes its meta.toml.
// An existing stub is left untouched and reported as os.ErrExist. When the
// write fails, the directories it created are removed again (only if
// empty), so no half-made stub is left behind; a failed removal is
// joined to the returned error.
func NewStub(iss Issue, status Status, due time.Time) (Plan, error) {
	dir, err := StubDir(iss.URL)
	if err != nil {
		return Plan{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), DirMode); err != nil {
		return Plan{}, fmt.Errorf("new stub: %w", err)
	}
	// Mkdir, not MkdirAll: it fails atomically when the stub exists.
	if err := os.Mkdir(dir, DirMode); err != nil {
		return Plan{}, fmt.Errorf("new stub %s: %w", dir, err)
	}
	p := New(iss.Title)
	p.Status = status
	p.Due = due
	p.Issues = []Issue{iss}
	p.Path = MetaPath(dir)
	if err := writeStub(p); err != nil {
		errs := []error{fmt.Errorf("new stub: %w", err)}
		for _, d := range []string{filepath.Join(dir, DirName), dir} {
			if rerr := os.Remove(d); rerr != nil && !os.IsNotExist(rerr) {
				errs = append(errs, fmt.Errorf("clean up %s: %w", d, rerr))
			}
		}
		return Plan{}, errors.Join(errs...)
	}
	return p, nil
}

// IsStub reports whether dir is an issue stub: not a git worktree, named
// with an issue number, and holding a plan whose issue has that number.
func IsStub(dir string) bool {
	name := filepath.Base(dir)
	if _, err := strconv.Atoi(name); err != nil || strings.ContainsAny(name, "+-") {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return false
	}
	p, err := Read(PathFor(dir))
	if err != nil {
		return false
	}
	for _, iss := range p.Issues {
		if _, num, err := IssueRef(iss.URL); err == nil && strconv.Itoa(num) == name {
			return true
		}
	}
	return false
}

// IsHome reports whether dir is the stub directory for issue url.
func IsHome(dir, url string) bool {
	sd, err := StubDir(url)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	return filepath.Clean(abs) == filepath.Clean(sd)
}

// CheckHome refuses checklist content on an issue whose stub is not dir.
func CheckHome(dir string, iss Issue) error {
	if !iss.HasChecklist() || IsHome(dir, iss.URL) {
		return nil
	}
	sd, err := StubDir(iss.URL)
	if err != nil {
		return fmt.Errorf("issue %s checklist needs a stub: %w", iss.URL, err)
	}
	return fmt.Errorf("issue %s checklist lives in its stub: work meta put -C %s", iss.URL, sd)
}

// EnsureStub returns the stub for iss, creating it (open, no due) from
// the bare issue when missing.
func EnsureStub(iss Issue) (string, error) {
	dir, err := StubDir(iss.URL)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if _, err := NewStub(iss.Bare(), StatusOpen, time.Time{}); err != nil {
			return "", err
		}
		return dir, nil
	}
	if !IsStub(dir) {
		return "", fmt.Errorf("%s exists but is not a stub for %s", dir, iss.URL)
	}
	return dir, nil
}

// StubIssue returns iss as its stub holds it, checklist included, or
// iss itself when there is no stub.
func StubIssue(iss Issue) Issue {
	sd, err := StubDir(iss.URL)
	if err != nil {
		return iss
	}
	sp, err := Read(MetaPath(sd))
	if err != nil {
		return iss
	}
	for _, x := range sp.Issues {
		if x.URL == iss.URL {
			return x
		}
	}
	return iss
}

// RelPath returns dir relative to ~/w (falls back to dir if it's
// outside).
func RelPath(dir string) string {
	if strings.HasPrefix(dir, WorkDir+"/") {
		return strings.TrimPrefix(dir, WorkDir+"/")
	}
	return dir
}
