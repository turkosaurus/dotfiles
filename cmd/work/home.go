package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

// An issue's checklist (deliverables, and issue-level change and deploy
// items) lives only in its stub. Every other plan holding the issue keeps
// its url, title, closed flag, and project stamp, and nothing else.

// hasChecklist reports whether iss carries any checklist content.
func hasChecklist(iss Issue) bool {
	return len(iss.Deliverable) > 0 || len(iss.Change) > 0 || len(iss.Deploy) > 0
}

// bareIssue returns iss without its checklist.
func bareIssue(iss Issue) Issue {
	iss.Deliverable, iss.Change, iss.Deploy = nil, nil, nil
	return iss
}

// isHome reports whether dir is the stub directory for issue url.
func isHome(dir, url string) bool {
	sd, err := stubDir(url)
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	return filepath.Clean(abs) == filepath.Clean(sd)
}

// checklistHomeError refuses checklist content on an issue whose stub is
// not dir.
func checklistHomeError(dir string, iss Issue) error {
	if !hasChecklist(iss) || isHome(dir, iss.URL) {
		return nil
	}
	sd, err := stubDir(iss.URL)
	if err != nil {
		return fmt.Errorf("issue %s checklist needs a stub: %w", iss.URL, err)
	}
	return fmt.Errorf("issue %s checklist lives in its stub: work meta put -C %s", iss.URL, sd)
}

// unionChecklist adds src's checklist to dst: entries are matched by
// text (deliverables) or action (items), and Done is ORed.
func unionChecklist(dst *Issue, src Issue) {
	for _, d := range src.Deliverable {
		i := slices.IndexFunc(dst.Deliverable, func(x deliverable) bool { return x.Text == d.Text })
		if i < 0 {
			dst.Deliverable = append(dst.Deliverable, d)
			continue
		}
		dst.Deliverable[i].Done = dst.Deliverable[i].Done || d.Done
	}
	dst.Change = unionItems(dst.Change, src.Change)
	dst.Deploy = unionItems(dst.Deploy, src.Deploy)
}

func unionItems(dst, src []item) []item {
	for _, it := range src {
		i := slices.IndexFunc(dst, func(x item) bool { return x.Action == it.Action })
		if i < 0 {
			dst = append(dst, it)
			continue
		}
		dst[i].Done = dst[i].Done || it.Done
	}
	return dst
}

// ensureStub returns the stub for iss, creating it (open, no due) from
// the bare issue when missing.
func ensureStub(iss Issue) (string, error) {
	dir, err := stubDir(iss.URL)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if _, err := newStub(bareIssue(iss), statusOpen, time.Time{}); err != nil {
			return "", err
		}
		return dir, nil
	}
	if !isStub(dir) {
		return "", fmt.Errorf("%s exists but is not a stub for %s", dir, iss.URL)
	}
	return dir, nil
}

// homeIssue merges iss's checklist into its stub, creating the stub when
// missing, and returns the stub dir.
func homeIssue(iss Issue) (string, error) {
	dir, err := ensureStub(iss)
	if err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	sp, err := readPlan(metaPath(dir))
	if err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	before := jsonTree(sp)
	i := slices.IndexFunc(sp.Issues, func(x Issue) bool { return x.URL == iss.URL })
	if i < 0 {
		sp.Issues = append(sp.Issues, bareIssue(iss))
		i = len(sp.Issues) - 1
	}
	unionChecklist(&sp.Issues[i], iss)
	if reflect.DeepEqual(jsonTree(sp), before) {
		return dir, nil
	}
	if err := writePlan(sp); err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	return dir, nil
}

// homeChecklists moves the checklist of every issue in p into that
// issue's stub and leaves p's issues bare. An issue whose stub is p
// itself keeps its checklist. p itself is not written.
func homeChecklists(p *plan) error {
	dir := filepath.Dir(filepath.Dir(p.Path))
	for i := range p.Issues {
		if !hasChecklist(p.Issues[i]) || p.Path != "" && isHome(dir, p.Issues[i].URL) {
			continue
		}
		if _, err := homeIssue(p.Issues[i]); err != nil {
			return err
		}
		p.Issues[i] = bareIssue(p.Issues[i])
	}
	return nil
}

// foldChecklists is the one-time fold for the plan in dir, a worktree:
// after a .trash copy of dir's .work/, every issue still carrying a
// checklist has it merged into the issue's stub (created if missing) and
// is left bare in dir. Homing and stripping use one fresh read, so
// nothing added after the first look is stripped without being homed.
// Returns the folded issue URLs. A stub dir is left alone.
func foldChecklists(dir string) ([]string, error) {
	p, err := readPlan(metaPath(dir))
	if err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	if foldURLs(dir, p) == nil {
		return nil, nil
	}
	if _, err := backupToTrash(worktreeAt(dir)); err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	fresh, err := readPlan(metaPath(dir))
	if err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	urls := foldURLs(dir, fresh)
	for i := range fresh.Issues {
		if !slices.Contains(urls, fresh.Issues[i].URL) {
			continue
		}
		if _, err := homeIssue(fresh.Issues[i]); err != nil {
			return nil, fmt.Errorf("fold: %w", err)
		}
		fresh.Issues[i] = bareIssue(fresh.Issues[i])
	}
	if len(urls) == 0 {
		return nil, nil
	}
	if err := writePlan(fresh); err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	return urls, nil
}

// foldURLs lists the issues in p, the plan in dir, carrying a checklist
// that belongs in another dir's stub.
func foldURLs(dir string, p plan) []string {
	var urls []string
	for _, iss := range p.Issues {
		if hasChecklist(iss) && !isHome(dir, iss.URL) && !slices.Contains(urls, iss.URL) {
			urls = append(urls, iss.URL)
		}
	}
	return urls
}

// homeWarnings prints a warning to w for each issue in the plan at
// planPath carrying a checklist that belongs in its stub. The next
// work sync folds it there.
func homeWarnings(w io.Writer, planPath string) {
	p, err := readPlan(planPath)
	if err != nil {
		return
	}
	dir := filepath.Dir(filepath.Dir(planPath))
	for _, iss := range p.Issues {
		if err := checklistHomeError(dir, iss); err != nil {
			fmt.Fprintln(w, escapeUnsafe(fmt.Sprintf("warning: %v (work sync folds it there)", err)))
		}
	}
}

// worktreeAt names dir ~/w/<repo>/<name> as a worktree, for trash paths.
func worktreeAt(dir string) worktree {
	rel, err := filepath.Rel(defaultWorkDir, dir)
	if err != nil {
		rel = filepath.Base(dir)
	}
	repo, name, ok := strings.Cut(filepath.ToSlash(rel), "/")
	if !ok {
		repo, name = "", repo
	}
	return worktree{Path: dir, Repo: repo, Branch: name}
}
