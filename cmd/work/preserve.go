package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// trashDirName is the dot-dir under ~/w where removed worktrees' plans and
// jobs are copied before removal. listWorktrees never lists dot-dirs.
const trashDirName = ".trash"

// trashNow stamps trash copies. Tests pin it.
var trashNow = time.Now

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

// trashCopy is what backupToTrash did: where it copied a dir's plan
// files, and the legacy files it refused to copy.
type trashCopy struct {
	dir     string   // "" when there was nothing to copy
	skipped []string // legacy files that were not regular files
}

// legacyFiles returns the legacy plan.toml and plan.md in dir that are
// regular files, and the paths of those that exist but are not: a
// symlink there could point the copy at any file the user can read.
func legacyFiles(dir string) (files, skipped []string, err error) {
	for _, name := range []string{plan.LegacyFile, planNotesFileName} {
		p := filepath.Join(dir, name)
		info, err := os.Lstat(p)
		switch {
		case os.IsNotExist(err):
			continue
		case err != nil:
			return nil, nil, fmt.Errorf("stat %q: %w", p, err)
		case !info.Mode().IsRegular():
			skipped = append(skipped, p)
		default:
			files = append(files, name)
		}
	}
	return files, skipped, nil
}

// backupToTrash copies wt's .work/, legacy plan.toml, and plan.md to
// ~/w/.trash/<repo>/<branch>-<YYYYMMDD-HHMMSS>/, returning that dir, or ""
// when none of them exist. The copy can be moved back as is. A legacy
// file that is not a regular file is skipped and reported.
func backupToTrash(wt worktree) (trashCopy, error) {
	work := filepath.Join(wt.Path, plan.DirName)
	hasWork, err := exists(work)
	if err != nil {
		return trashCopy{}, err
	}
	files, skipped, err := legacyFiles(wt.Path)
	if err != nil {
		return trashCopy{}, err
	}
	tc := trashCopy{skipped: skipped}
	if !hasWork && len(files) == 0 {
		return tc, nil
	}
	base := filepath.Join(defaultWorkDir, trashDirName, wt.Repo,
		branchSlug(wt.Branch)+"-"+trashNow().Format("20060102-150405"))
	if err := os.MkdirAll(filepath.Dir(base), plan.DirMode); err != nil {
		return trashCopy{}, fmt.Errorf("trash: %w", err)
	}
	dest, err := newTrashDir(base)
	if err != nil {
		return trashCopy{}, err
	}
	if hasWork {
		if err := copyTree(work, filepath.Join(dest, plan.DirName)); err != nil {
			return trashCopy{}, fmt.Errorf("trash: %w", err)
		}
	}
	for _, name := range files {
		if err := copyFile(filepath.Join(wt.Path, name), filepath.Join(dest, name)); err != nil {
			return trashCopy{}, fmt.Errorf("trash: %w", err)
		}
	}
	tc.dir = dest
	return tc, nil
}

// maxTrashSuffix bounds the -2, -3, ... suffixes newTrashDir tries.
const maxTrashSuffix = 100

// newTrashDir creates base, or base-2, base-3, ... when an earlier copy
// in the same second holds the name. Mkdir, not MkdirAll: never write
// into an earlier copy.
func newTrashDir(base string) (string, error) {
	dest := base
	for n := 2; ; n++ {
		err := os.Mkdir(dest, plan.DirMode)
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
		// The plan lock guards a live dir; a copy of it restores nothing.
		if rel == plan.LockFile {
			return nil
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

// copyFile copies the regular file src to dst with src's mode. It never
// follows a symlink at src, and checks the file it opened, so a swap
// after a caller's Lstat cannot redirect the read.
func copyFile(src, dst string) error {
	// O_NONBLOCK: a FIFO swapped in must not hang the open.
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	defer func() { _ = f.Close() }() // read-only
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("copy %s: not a regular file", src)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return nil
}

// preservePending runs before every worktree removal. It copies the
// worktree's .work/, legacy plan.toml, and plan.md to ~/w/.trash whenever
// any exists, whatever the plan holds and even when it fails to parse.
// On error callers must not remove the worktree.
func preservePending(wt worktree) (trashCopy, error) {
	return backupToTrash(wt)
}

// hasToDos reports whether p holds checklist items: issue deliverables
// or change/deploy items on an issue or PR.
func hasToDos(p plan.Plan) bool {
	for _, iss := range p.Issues {
		if iss.HasChecklist() {
			return true
		}
	}
	for _, pr := range p.PRs {
		if len(pr.Change) > 0 || len(pr.Deploy) > 0 {
			return true
		}
	}
	return false
}

// preserveStale copies a non-git leftover dir's .work/ and plan to
// ~/w/.trash when it holds checklist items, then removes its plan files
// so repeat syncs don't copy it again. Returns the trash dir, or "".
// staleNeedsBackup reports whether a stale dir's plan files must be
// copied to .trash before the rm -rf that sync suggests: always when
// the plan cannot be read (its content is unknown), else when it holds
// checklist items.
func staleNeedsBackup(wt worktree) bool {
	p, err := plan.Read(plan.PathFor(wt.Path))
	if err != nil {
		_, statErr := os.Stat(plan.PathFor(wt.Path))
		return statErr == nil
	}
	return hasToDos(p)
}

func preserveStale(wt worktree) (trashCopy, error) {
	if !staleNeedsBackup(wt) {
		return trashCopy{}, nil
	}
	tc, err := backupToTrash(wt)
	if err != nil {
		return trashCopy{}, err
	}
	if err := plan.RemoveFiles(wt.Path); err != nil {
		return tc, fmt.Errorf("remove stale plan: %w", err)
	}
	return tc, nil
}
