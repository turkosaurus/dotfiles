package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// unionChecklist adds src's checklist to dst: entries are matched by
// text (deliverables) or action (items), and Done is ORed.
func unionChecklist(dst *plan.Issue, src plan.Issue) {
	for _, d := range src.Deliverable {
		i := slices.IndexFunc(dst.Deliverable, func(x plan.Deliverable) bool { return x.Text == d.Text })
		if i < 0 {
			dst.Deliverable = append(dst.Deliverable, d)
			continue
		}
		dst.Deliverable[i].Done = dst.Deliverable[i].Done || d.Done
	}
	dst.Change = unionItems(dst.Change, src.Change)
	dst.Deploy = unionItems(dst.Deploy, src.Deploy)
}

func unionItems(dst, src []plan.Item) []plan.Item {
	for _, it := range src {
		i := slices.IndexFunc(dst, func(x plan.Item) bool { return x.Action == it.Action })
		if i < 0 {
			dst = append(dst, it)
			continue
		}
		dst[i].Done = dst[i].Done || it.Done
	}
	return dst
}

// homeIssue merges iss's checklist into its stub, creating the stub when
// missing, and returns the stub dir.
func homeIssue(iss plan.Issue) (_ string, err error) {
	dir, err := plan.EnsureStub(iss)
	if err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	unlock, err := plan.Lock(dir)
	if err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	defer func() { err = errors.Join(err, unlock()) }()
	sp, err := plan.Read(plan.MetaPath(dir))
	if err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	before := jsonTree(sp)
	i := slices.IndexFunc(sp.Issues, func(x plan.Issue) bool { return x.URL == iss.URL })
	if i < 0 {
		sp.Issues = append(sp.Issues, iss.Bare())
		i = len(sp.Issues) - 1
	}
	unionChecklist(&sp.Issues[i], iss)
	if reflect.DeepEqual(jsonTree(sp), before) {
		return dir, nil
	}
	if err := plan.Write(sp); err != nil {
		return "", fmt.Errorf("home %s: %w", iss.URL, err)
	}
	return dir, nil
}

// homeChecklists moves the checklist of every issue in p into that
// issue's stub and leaves p's issues bare. An issue whose stub is p
// itself keeps its checklist. p itself is not written.
func homeChecklists(p *plan.Plan) error {
	dir := filepath.Dir(filepath.Dir(p.Path))
	for i := range p.Issues {
		if !p.Issues[i].HasChecklist() || p.Path != "" && plan.IsHome(dir, p.Issues[i].URL) {
			continue
		}
		if _, err := homeIssue(p.Issues[i]); err != nil {
			return err
		}
		p.Issues[i] = p.Issues[i].Bare()
	}
	return nil
}

// foldChecklists is the one-time fold for the plan in dir, a worktree:
// after a .trash copy of dir's .work/, every issue still carrying a
// checklist has it merged into the issue's stub (created if missing) and
// is left bare in dir. Homing and stripping use one fresh read, so
// nothing added after the first look is stripped without being homed.
// Returns the folded issue URLs. A stub dir is left alone. dir stays
// locked throughout; each stub is locked only while homeIssue writes it.
func foldChecklists(dir string) (_ []string, err error) {
	unlock, err := plan.Lock(dir)
	if err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	defer func() { err = errors.Join(err, unlock()) }()
	p, err := plan.Read(plan.MetaPath(dir))
	if err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	if foldURLs(dir, p) == nil {
		return nil, nil
	}
	trash, err := backupToTrash(worktreeAt(dir))
	if err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	for _, p := range trash.skipped {
		log.Warn("fold: not backed up", log.Args("path", tty.Escape(p),
			"why", "not a regular file"))
	}
	fresh, err := plan.Read(plan.MetaPath(dir))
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
		fresh.Issues[i] = fresh.Issues[i].Bare()
	}
	if len(urls) == 0 {
		return nil, nil
	}
	if err := plan.Write(fresh); err != nil {
		return nil, fmt.Errorf("fold: %w", err)
	}
	return urls, nil
}

// foldURLs lists the issues in p, the plan in dir, carrying a checklist
// that belongs in another dir's stub.
func foldURLs(dir string, p plan.Plan) []string {
	var urls []string
	for _, iss := range p.Issues {
		if iss.HasChecklist() && !plan.IsHome(dir, iss.URL) && !slices.Contains(urls, iss.URL) {
			urls = append(urls, iss.URL)
		}
	}
	return urls
}

// homeWarnings returns one error for each issue in the plan at planPath
// carrying a checklist that belongs in its stub. The next work sync
// folds it there.
func homeWarnings(planPath string) []error {
	p, err := plan.Read(planPath)
	if err != nil {
		return nil
	}
	dir := filepath.Dir(filepath.Dir(planPath))
	var errs []error
	for _, iss := range p.Issues {
		if err := plan.CheckHome(dir, iss); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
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
