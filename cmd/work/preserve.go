package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"
)

// trashDirName is the dot-dir under ~/w where removed worktrees' plans and
// jobs are copied before removal. listWorktrees never lists dot-dirs.
const trashDirName = ".trash"

// trashNow stamps trash copies. Tests pin it.
var trashNow = time.Now

// stubIssue returns the issue whose stub would hold p: its first [[issue]],
// when that is a GitHub issue URL.
func stubIssue(p plan) (Issue, bool) {
	if len(p.Issues) == 0 {
		return Issue{}, false
	}
	if _, _, err := issueRef(p.Issues[0].URL); err != nil {
		return Issue{}, false
	}
	return p.Issues[0], true
}

// mergeIntoStub folds src into the stub for its first issue, creating the
// stub with status and src's due date when missing. tasks[] are deduplicated
// by exact string, the slug is taken only when the stub has none, the
// stub's issue gains src's checklist (see unionChecklist), other issues
// are appended bare with their checklists homed in their own stubs, and
// PRs are appended by URL. src's file is never written. Returns the stub dir.
func mergeIntoStub(src plan, status statusKind) (string, error) {
	first, ok := stubIssue(src)
	if !ok {
		return "", fmt.Errorf("merge into stub: %s has no issue", src.Title)
	}
	dir, err := stubDir(first.URL)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if first.Title == "" {
			first.Title = src.Title
		}
		if _, err := newStub(first, status, src.Due); err != nil {
			return "", err
		}
	} else if !isStub(dir) {
		return "", fmt.Errorf("merge into stub: %s exists but is not a stub for %s", dir, first.URL)
	}
	sp, err := readPlan(planPathFor(dir))
	if err != nil {
		return "", fmt.Errorf("merge into stub: %w", err)
	}
	before := jsonTree(sp)
	for _, t := range src.Tasks {
		if !slices.Contains(sp.Tasks, t) {
			sp.Tasks = append(sp.Tasks, t)
		}
	}
	if sp.Slug == "" {
		sp.Slug = src.Slug
	}
	for _, iss := range src.Issues {
		if iss.URL == "" {
			continue
		}
		// Another issue's checklist goes to that issue's own stub.
		if !isHome(dir, iss.URL) && hasChecklist(iss) {
			if _, err := homeIssue(iss); err != nil {
				return "", fmt.Errorf("merge into stub: %w", err)
			}
			iss = bareIssue(iss)
		}
		i := slices.IndexFunc(sp.Issues, func(x Issue) bool { return x.URL == iss.URL })
		if i < 0 {
			sp.Issues = append(sp.Issues, iss)
			continue
		}
		unionChecklist(&sp.Issues[i], iss)
	}
	for _, pr := range src.PRs {
		if pr.URL != "" && !slices.ContainsFunc(sp.PRs, func(x PR) bool { return x.URL == pr.URL }) {
			sp.PRs = append(sp.PRs, pr)
		}
	}
	if reflect.DeepEqual(jsonTree(sp), before) {
		return dir, nil
	}
	if err := writePlan(sp); err != nil {
		return "", fmt.Errorf("merge into stub: %w", err)
	}
	return dir, nil
}

// exists reports whether p exists. Errors other than not-exist are returned.
func exists(p string) (bool, error) {
	_, err := os.Stat(p)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("stat %q: %w", p, err)
}

// planNotesFileName is the freeform, gitignored scratchpad beside a plan.
// git worktree remove deletes it with the checkout.
const planNotesFileName = "plan.md"

// backupToTrash copies wt's .work/, legacy plan.toml, and plan.md to
// ~/w/.trash/<repo>/<branch>-<YYYYMMDD-HHMMSS>/, returning that dir, or ""
// when none of them exist. The copy can be moved back as is.
func backupToTrash(wt worktree) (string, error) {
	work := filepath.Join(wt.Path, workDirName)
	hasWork, err := exists(work)
	if err != nil {
		return "", err
	}
	var files []string
	for _, name := range []string{legacyPlanFileName, planNotesFileName} {
		ok, err := exists(filepath.Join(wt.Path, name))
		if err != nil {
			return "", err
		}
		if ok {
			files = append(files, name)
		}
	}
	if !hasWork && len(files) == 0 {
		return "", nil
	}
	base := filepath.Join(defaultWorkDir, trashDirName, wt.Repo,
		branchSlug(wt.Branch)+"-"+trashNow().Format("20060102-150405"))
	if err := os.MkdirAll(filepath.Dir(base), workDirMode); err != nil {
		return "", fmt.Errorf("trash: %w", err)
	}
	dest, err := newTrashDir(base)
	if err != nil {
		return "", err
	}
	if hasWork {
		if err := copyTree(work, filepath.Join(dest, workDirName)); err != nil {
			return "", fmt.Errorf("trash: %w", err)
		}
	}
	for _, name := range files {
		if err := copyFile(filepath.Join(wt.Path, name), filepath.Join(dest, name)); err != nil {
			return "", fmt.Errorf("trash: %w", err)
		}
	}
	return dest, nil
}

// maxTrashSuffix bounds the -2, -3, ... suffixes newTrashDir tries.
const maxTrashSuffix = 100

// newTrashDir creates base, or base-2, base-3, ... when an earlier copy
// in the same second holds the name. Mkdir, not MkdirAll: never write
// into an earlier copy.
func newTrashDir(base string) (string, error) {
	dest := base
	for n := 2; ; n++ {
		err := os.Mkdir(dest, workDirMode)
		if err == nil {
			return dest, nil
		}
		if !errors.Is(err, fs.ErrExist) || n > maxTrashSuffix {
			return "", fmt.Errorf("trash: %w", err)
		}
		dest = fmt.Sprintf("%s-%d", base, n)
	}
}

// copyTree copies the directory src to dst, keeping file modes and
// recreating symlinks rather than following them.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case info.Mode().IsRegular():
			return copyFile(p, target)
		}
		return fmt.Errorf("copy %s: not a regular file", p)
	})
}

// copyFile copies the regular file src to dst with src's mode.
func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return nil
}

// preservePending runs before every worktree removal. It copies the
// worktree's .work/, legacy plan.toml, and plan.md to ~/w/.trash whenever
// any exists, whatever the plan holds and even when it fails to parse. Then,
// when mergeTasks is set and a readable plan has pending tasks[] and an
// issue, tasks[] are merged into that issue's stub (created if missing).
// Returns the stub dir and the trash dir ("" when not used). A failed copy
// is returned as an error before anything is merged; callers must not
// remove the worktree then.
func preservePending(wt worktree, mergeTasks bool) (stub, trash string, err error) {
	trash, err = backupToTrash(wt)
	if err != nil {
		return "", "", err
	}
	if !mergeTasks {
		return "", trash, nil
	}
	p, rerr := readPlan(planPathFor(wt.Path))
	if rerr != nil || len(p.Tasks) == 0 {
		return "", trash, nil
	}
	if _, ok := stubIssue(p); !ok {
		return "", trash, nil
	}
	status := p.Status
	// Pending work on a closed plan is still live work.
	if status == statusClosed || status == "" {
		status = statusWorking
	}
	stub, err = mergeIntoStub(p, status)
	if err != nil {
		return "", trash, err
	}
	return stub, trash, nil
}

// preserveStale copies a non-git leftover dir's .work/ and plan to
// ~/w/.trash when it holds pending tasks, then removes its plan files so
// repeat syncs don't copy it again. Returns the trash dir, or "".
func preserveStale(wt worktree) (string, error) {
	p, err := readPlan(planPathFor(wt.Path))
	if err != nil || len(p.Tasks) == 0 {
		return "", nil
	}
	dest, err := backupToTrash(wt)
	if err != nil {
		return "", err
	}
	if err := removePlanFiles(wt.Path); err != nil {
		return dest, fmt.Errorf("remove stale plan: %w", err)
	}
	return dest, nil
}
