package main

import (
	"fmt"
	"os"
)

type pushCmd struct {
	All bool `arg:"-a,--all" help:"every worktree and stub under ~/w (default: current only)"`
}

// runPush pushes the footer changes `work sync` reports as pending. It
// needs a terminal for its [y/N]; --yes never answers it.
func runPush(c *pushCmd) error {
	if !stdinIsTerminal() {
		return footerPush(os.Stdout, nil, nil, false, nil)
	}
	dirs, err := footerDirs(c.All)
	if err != nil {
		return fmt.Errorf("push: %w", err)
	}
	return footerPush(os.Stdout, dirs, ghBodyStore{}, true, footerConfirm(os.Stdout))
}

// footerDirs returns the plans a footer pass covers: the current worktree
// or stub, or with all every stub and live git worktree under ~/w.
func footerDirs(all bool) ([]string, error) {
	if !all {
		wt, err := currentWorktree()
		if err != nil {
			return nil, err
		}
		if wt.Unmigrated {
			return nil, errUnmigrated
		}
		return []string{wt.Path}, nil
	}
	wts, err := listWorktrees()
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, wt := range wts {
		if wt.Stub || !wt.Unmigrated && isGitWorktree(wt.Path) {
			dirs = append(dirs, wt.Path)
		}
	}
	return dirs, nil
}
